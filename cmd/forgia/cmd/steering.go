package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

func init() {
	rootCmd.AddCommand(newSteeringCmd())
}

func newSteeringCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "steering",
		Short: "Install, activate, upgrade and resolve steering packages",
		Long: `Steering packages are ZIP archives of declarative guides. A managed vault
records its exact selection in .forgia/steering.toml. Restore verifies locked
packages, and can contact authorized sources only with explicit network access.
Legacy vaults continue to use local archives and pins.json.
Every command supports --json (exactly one canonical JSON line on stdout).

Exit codes: 0 success, 1 precondition failed (a refused package, a version
that is not installed, a changed file), 2 usage or invalid input, 3 conflict
(other content at a target, a stale expected revision), 4 policy, vault or
I/O failure.`,
	}
	c.AddCommand(newSteeringInstallCmd(), newSteeringPinCmd(false), newSteeringPinCmd(true), newSteeringResolveCmd(), newSteeringAddCmd(), newSteeringImpactCmd(), newSteeringInitCmd(), newSteeringRestoreCmd())
	return c
}

// runSteering opens the project vault of "." and reports the outcome of fn.
func runSteering(cmd *cobra.Command, fn func(ctx context.Context, store *vault.Store) (map[string]any, string, error)) error {
	asJSON := wantJSON(cmd)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	sf, err := openSurface(ctx, ".")
	if err != nil {
		return emitError(cmd, asJSON, err)
	}
	defer sf.close()
	result, text, err := fn(ctx, sf.store)
	if err != nil {
		return emitError(cmd, asJSON, err)
	}
	return emitResult(cmd, asJSON, result, func(w io.Writer) { fmt.Fprintln(w, text) })
}

// readArchiveFile reads a local package file: a regular file, read up to one
// byte past the archive limit (the size rule then refuses a larger one).
func readArchiveFile(name string) ([]byte, error) {
	pre, err := os.Stat(name)
	if err != nil {
		return nil, usageErr("the package file cannot be found")
	}
	if !pre.Mode().IsRegular() {
		return nil, usageErr("the package file is not a regular file")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, usageErr("the package file cannot be opened")
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || !os.SameFile(pre, fi) {
		return nil, usageErr("the package file is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, steering.MaxArchiveBytes+1))
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "the package file cannot be read")
	}
	return data, nil
}

func newSteeringInstallCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "install <zip> --sha256 <hex>",
		Short: "Verify a local package ZIP and install it (it is not activated)",
		Args:  argsRange(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			want, _ := cmd.Flags().GetString("sha256")
			if want == "" {
				return emitError(cmd, wantJSON(cmd), usageErr("--sha256 is required: the expected SHA-256 of the package ZIP"))
			}
			return runSteering(cmd, func(ctx context.Context, store *vault.Store) (map[string]any, string, error) {
				data, err := readArchiveFile(args[0])
				if err != nil {
					return nil, "", err
				}
				pkg, err := steering.ReadPackage(data, want)
				if err != nil {
					return nil, "", err
				}
				rec, installed, err := steering.Install(ctx, store, pkg)
				if err != nil {
					return nil, "", err
				}
				files := 1 + len(pkg.Manifest.Documents) + len(pkg.Manifest.Examples)
				state := "installed"
				if !installed {
					state = "already installed"
				}
				return map[string]any{"id": rec.ID, "version": rec.Version, "package_digest": rec.PackageDigest,
						"archive_sha256": rec.ArchiveSHA256, "archive_size": rec.ArchiveSize, "files": files, "installed": installed},
					fmt.Sprintf("%s %s@%s (%d files, package digest %s)", state, rec.ID, rec.Version, files, rec.PackageDigest), nil
			})
		},
	}
	c.Flags().String("sha256", "", "expected SHA-256 of the package ZIP (required)")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

// newSteeringPinCmd builds activate (upgrade false) or upgrade.
func newSteeringPinCmd(upgrade bool) *cobra.Command {
	c := &cobra.Command{
		Use:   "activate <id>@<version>",
		Short: "Pin an installed version as the active version of its package",
		Args:  argsRange(1, 1),
	}
	if upgrade {
		c.Use = "upgrade <id> --to <version>"
		c.Short = "Move one active steering package to an exact higher version"
		c.Flags().String("to", "", "the exact target version (required)")
		addPackageLocatorFlags(c)
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		req := steering.PinRequest{ID: args[0]}
		if upgrade {
			req.Version, _ = cmd.Flags().GetString("to")
		} else {
			req.ID, req.Version, _ = strings.Cut(args[0], "@")
		}
		req.Scopes, _ = cmd.Flags().GetStringArray("scope")
		req.AllScopes, _ = cmd.Flags().GetBool("all-scopes")
		req.ExpectedRevision, _ = cmd.Flags().GetString("expected-revision")
		if !steering.ValidID(req.ID) || !steering.ValidVersion(req.Version) {
			return emitError(cmd, wantJSON(cmd), usageErr("give %s with an exact MAJOR.MINOR.PATCH version", c.Use))
		}
		return runSteering(cmd, func(ctx context.Context, store *vault.Store) (map[string]any, string, error) {
			change := steering.Activate
			if upgrade {
				selection, err := steering.ReadProjectSelection(ctx, store)
				if err != nil {
					return nil, "", err
				}
				if selection.Revision != "" {
					return runManagedChange(ctx, store, cmd, req, true)
				}
				if managedOptionsUsed(cmd) {
					return nil, "", usageErr("source flags require a managed steering vault")
				}
				change = steering.Upgrade
			}
			res, err := change(ctx, store, req)
			if err != nil {
				return nil, "", err
			}
			out := map[string]any{"id": res.Pin.ID, "version": res.Pin.Version, "package_digest": res.Pin.PackageDigest,
				"archive_sha256": res.Pin.ArchiveSHA256, "scopes": res.Pin.Scopes, "pins_revision": res.PinsRevision, "changed": res.Changed}
			text := fmt.Sprintf("active: %s@%s, scopes [%s]", res.Pin.ID, res.Pin.Version, strings.Join(res.Pin.Scopes, ", "))
			if upgrade {
				out["from_version"] = res.FromVersion
				text += fmt.Sprintf(" (was %s, still installed)", res.FromVersion)
			}
			if !res.Changed {
				text += " (unchanged)"
			}
			return out, text, nil
		})
	}
	c.Flags().StringArray("scope", nil, "select a scope of the package (repeatable)")
	c.Flags().Bool("all-scopes", false, "select every scope the version declares")
	c.Flags().String("expected-revision", "", "change selection only at this manifest or pins revision")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newSteeringResolveCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "resolve",
		Short: "Print the verified list of guides of the active packages",
		Args:  argsRange(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			phase, _ := cmd.Flags().GetString("phase")
			return runSteering(cmd, func(ctx context.Context, store *vault.Store) (map[string]any, string, error) {
				list, err := steering.Resolve(ctx, store, phase)
				if err != nil {
					return nil, "", err
				}
				// the result object is the resolved list itself
				raw, err := json.Marshal(list)
				if err != nil {
					return nil, "", err
				}
				var out map[string]any
				dec := json.NewDecoder(bytes.NewReader(raw))
				dec.UseNumber()
				if err := dec.Decode(&out); err != nil {
					return nil, "", err
				}
				var b strings.Builder
				fmt.Fprintf(&b, "%d package(s), %d document(s)", len(list.Packages), len(list.Documents))
				for _, d := range list.Documents {
					fmt.Fprintf(&b, "\n  %s  %s  [%s]  %s", d.Ref, d.SHA256, strings.Join(d.Phases, ","), d.Path)
				}
				return out, b.String(), nil
			})
		},
	}
	c.Flags().String("phase", "", "list only documents of one phase: design, implement or verify")
	jsonFlag(c)
	usageFuncs(c)
	return c
}
