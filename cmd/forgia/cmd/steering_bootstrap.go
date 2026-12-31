package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/spf13/cobra"
)

func addSteeringProjectFlags(cmd *cobra.Command, prefix string) {
	cmd.Flags().String(prefix+"release", "", "exact Forgia release (defaults to the running release)")
	cmd.Flags().String(prefix+"source-name", "", "name for a configured project source")
	cmd.Flags().String(prefix+"github-repo", "", "explicit public GitHub release repository as owner/repository")
	cmd.Flags().String(prefix+"local-directory", "", "project-relative package directory")
	cmd.Flags().String(prefix+"https-directory", "", "custom HTTPS package directory")
	cmd.Flags().String(prefix+"catalog-sha256", "", "trusted SHA-256 of the catalogue for this exact Forgia release")
}

func steeringProjectOptions(cmd *cobra.Command, prefix string) (steering.ProjectInitOptions, error) {
	flag := func(name string) string { value, _ := cmd.Flags().GetString(prefix + name); return value }
	options := steering.ProjectInitOptions{
		Release: flag("release"), SourceName: flag("source-name"), CatalogSHA256: flag("catalog-sha256"),
	}
	if options.Release == "" {
		options.Release = strings.TrimPrefix(Version, "v")
	}
	if !steering.ValidVersion(options.Release) {
		return options, usageErr("give --%srelease with an exact Forgia release", prefix)
	}
	for _, source := range []steering.ProjectSource{
		{Kind: "github-release", Repository: flag("github-repo")},
		{Kind: "local-directory", Path: flag("local-directory")},
		{Kind: "https-directory", URL: flag("https-directory")},
	} {
		if source.Repository == "" && source.Path == "" && source.URL == "" {
			continue
		}
		if options.Source.Kind != "" {
			return options, usageErr("select exactly one steering source location")
		}
		options.Source = source
	}
	if options.SourceName == "" && options.Source.Kind != "" {
		options.SourceName = "project"
	}
	if options.SourceName != "" && options.Source.Kind == "" {
		return options, usageErr("a named steering source needs a location")
	}
	return options, options.Validate()
}

func newSteeringInitCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "init",
		Short: "Create an empty steering manifest in an initialized vault",
		Args:  argsRange(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			request, err := steeringProjectOptions(cmd, "")
			if err != nil {
				return emitError(cmd, wantJSON(cmd), err)
			}
			return runSteering(cmd, func(ctx context.Context, store *vault.Store) (map[string]any, string, error) {
				result, written, err := steering.InitProjectSelection(ctx, store, request)
				if err != nil {
					return nil, "", err
				}
				out := map[string]any{"manifest": steering.ProjectManifestPath, "manifest_revision": result.Revision,
					"release": result.Manifest.ForgiaRelease, "catalogue_source": result.Manifest.CatalogSource, "written": written}
				// FD-017: the selection is written as before and no ignore file is
				// edited; a vault whose ignore file blocks a clone resume gets one
				// warning (the "warnings" member with --json, stderr otherwise).
				if warning := steering.CloneResumeWarning(ctx, store); warning != "" {
					if wantJSON(cmd) {
						out["warnings"] = []string{warning}
					} else {
						fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+warning)
					}
				}
				return out, fmt.Sprintf("%s (Forgia %s)", steering.ProjectManifestPath, result.Manifest.ForgiaRelease), nil
			})
		},
	}
	addSteeringProjectFlags(c, "")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newSteeringRestoreCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "restore [<id>@<version>]",
		Short: "Restore the exact active steering selection or one retained package",
		Args:  argsRange(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			request := steering.RestoreRequest{Access: sourceAccess(cmd)}
			if len(args) != 0 {
				var ok bool
				request.ID, request.Version, ok = strings.Cut(args[0], "@")
				if !ok || !steering.ValidID(request.ID) || !steering.ValidVersion(request.Version) {
					return emitError(cmd, wantJSON(cmd), usageErr("give a package ID with an exact MAJOR.MINOR.PATCH version"))
				}
			}
			return runSteering(cmd, func(ctx context.Context, store *vault.Store) (map[string]any, string, error) {
				result, err := steering.RestoreProject(ctx, store, request)
				if err != nil {
					return nil, "", err
				}
				out, err := steeringObject(result)
				if err != nil {
					return nil, "", err
				}
				var text strings.Builder
				fmt.Fprintf(&text, "%d package(s) verified", len(result.Packages))
				for _, item := range result.Packages {
					fmt.Fprintf(&text, "\n  %s@%s  %s", item.ID, item.Version, item.From)
				}
				return out, text.String(), nil
			})
		},
	}
	addSourceAccessFlags(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}
