package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/spf13/cobra"
)

func addSourceAccessFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("network", false, "allow downloads from authorized steering sources")
	cmd.Flags().StringArray("allow-origin", nil, "authorize an exact HTTPS origin or github.com/owner/repository (repeatable)")
}

func sourceAccess(cmd *cobra.Command) steering.SourceAccess {
	network, _ := cmd.Flags().GetBool("network")
	origins, _ := cmd.Flags().GetStringArray("allow-origin")
	return steering.SourceAccess{Network: network, AllowedOrigins: origins}
}

func addPackageLocatorFlags(cmd *cobra.Command) {
	addSourceAccessFlags(cmd)
	cmd.Flags().String("source", "", "named project source for an explicitly pinned package")
	cmd.Flags().String("tag", "", "exact release tag or directory for an explicitly pinned package")
	cmd.Flags().String("asset", "", "archive file name for an explicitly pinned package")
	cmd.Flags().String("sha256", "", "expected SHA-256 of an explicit ZIP archive")
	cmd.Flags().String("package-digest", "", "expected SHA-256 of the steering.json inside an explicit archive")
}

func packageLocator(cmd *cobra.Command, id, version string, scopes []string) steering.LockedPackage {
	stringFlag := func(name string) string { value, _ := cmd.Flags().GetString(name); return value }
	return steering.LockedPackage{
		ID: id, Version: version, Scopes: scopes, Source: stringFlag("source"), ReleaseTag: stringFlag("tag"),
		Asset: stringFlag("asset"), ArchiveSHA256: stringFlag("sha256"), PackageDigest: stringFlag("package-digest"),
	}
}

func managedOptionsUsed(cmd *cobra.Command) bool {
	for _, name := range []string{"network", "allow-origin", "source", "tag", "asset", "sha256", "package-digest"} {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

func steeringObject(value any) (map[string]any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	err = decoder.Decode(&out)
	return out, err
}

func runManagedChange(ctx context.Context, store *vault.Store, cmd *cobra.Command, req steering.PinRequest, upgrade bool) (map[string]any, string, error) {
	kit, err := newKit(store, steeringFor(ctx))
	if err != nil {
		return nil, "", err
	}
	result, err := steering.ChangeProjectPackage(ctx, store, kit.Env, steering.ProjectPackageChange{
		Target: packageLocator(cmd, req.ID, req.Version, req.Scopes), Access: sourceAccess(cmd),
		ExpectedRevision: req.ExpectedRevision, Upgrade: upgrade, AllScopes: req.AllScopes,
	})
	if err != nil {
		return nil, "", err
	}
	out, err := steeringObject(result)
	if err != nil {
		return nil, "", err
	}
	var text strings.Builder
	fmt.Fprintf(&text, "active: %s@%s, %d affected SDD(s)", result.Package.ID, result.Package.Version, len(result.Impact))
	for _, impact := range result.Impact {
		fmt.Fprintf(&text, "\n  %s/%s  %s", impact.FD, impact.SDD, impact.Action)
	}
	return out, text.String(), nil
}

func newSteeringAddCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "add <id>[@<version>]",
		Short: "Add one exact package to the project steering manifest",
		Args:  argsRange(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, version, explicitVersion := strings.Cut(args[0], "@")
			if !steering.ValidID(id) || explicitVersion && !steering.ValidVersion(version) {
				return emitError(cmd, wantJSON(cmd), usageErr("give a package ID with an optional exact MAJOR.MINOR.PATCH version"))
			}
			scopes, _ := cmd.Flags().GetStringArray("scope")
			all, _ := cmd.Flags().GetBool("all-scopes")
			expected, _ := cmd.Flags().GetString("expected-revision")
			request := steering.PinRequest{ID: id, Version: version, Scopes: scopes, AllScopes: all, ExpectedRevision: expected}
			return runSteering(cmd, func(ctx context.Context, store *vault.Store) (map[string]any, string, error) {
				return runManagedChange(ctx, store, cmd, request, false)
			})
		},
	}
	addPackageLocatorFlags(c)
	c.Flags().StringArray("scope", nil, "select a scope of the package (repeatable)")
	c.Flags().Bool("all-scopes", false, "select every scope the version declares")
	c.Flags().String("expected-revision", "", "only change the project manifest at this revision")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newSteeringImpactCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "impact <id>",
		Short: "Inspect steering changes affecting SDDs that cite a package",
		Args:  argsRange(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSteering(cmd, func(ctx context.Context, store *vault.Store) (map[string]any, string, error) {
				kit, err := newKit(store, steeringFor(ctx))
				if err != nil {
					return nil, "", err
				}
				impact, err := steering.ProjectPackageImpact(ctx, store, kit.Env, args[0])
				if err != nil {
					return nil, "", err
				}
				var text strings.Builder
				fmt.Fprintf(&text, "%d SDD(s) affected by %s", len(impact), args[0])
				for _, item := range impact {
					fmt.Fprintf(&text, "\n  %s/%s  %s", item.FD, item.SDD, item.Action)
				}
				return map[string]any{"package": args[0], "impact": impact}, text.String(), nil
			})
		},
	}
	jsonFlag(c)
	usageFuncs(c)
	return c
}
