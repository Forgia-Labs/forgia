package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/migration"
	"github.com/forgia-labs/forgia/internal/vault"
)

func init() {
	rootCmd.AddCommand(newMigrationCmd())
}

// migrationSteeringPrefix is the prefix of the project steering flags, the
// same as on `forgia init --steering`.
const migrationSteeringPrefix = "steering-"

func newMigrationCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "migration",
		Short: "Plan and apply the move of an existing vault to the managed layout",
		Long: `A vault created by Forgia 0.9.1 or earlier carries the Dev Guide as plain files.
The migration builds a new managed vault beside it, recovers only the
architecture files, contexts, FDs and SDDs that Forgia can verify, and keeps
the whole original vault as the sibling directory forgia/.

forgia migration plan is read-only: it prints what would be carried, recovered
and left for a person, whether the migration may run, and the plan digest.
forgia migration apply runs the plan with that digest.`,
	}
	c.AddCommand(newMigrationPlanCmd())
	c.AddCommand(newMigrationApplyCmd())
	return c
}

func newMigrationPlanCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "plan",
		Short: "Print the read-only migration plan and its digest",
		Long: `Reads the vault through its deny policy and prints the migration plan
(forgia.migration-plan/v1): the source head, the base files that are carried,
the scaffold files that are new or replace something, the recovered items, the
manual list with a stable reason for each entry, what is never imported, the
policy and ignore-file findings, enable and the plan digest.

Nothing is created, changed or locked. The same vault, the same binary and the
same flags give the same bytes. The project steering flags are those of
forgia init --steering; they are recorded in the plan, so other flags give
another digest.

Exit codes: 0 the plan was printed (also when enable is false), 1 the vault is
managed or already migrated (precondition_failed, migration_not_applicable),
2 usage, 4 no vault, policy, format or I/O failure.`,
		Args: argsRange(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			asJSON := wantJSON(cmd)
			options, err := steeringProjectOptions(cmd, migrationSteeringPrefix)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			store, err := vault.OpenStore(".")
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			defer store.Close()
			// The kit validates paired contracts and verifies their records,
			// read-only; no steering view is needed for an unmanaged vault.
			kit, err := newKit(store, nil)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			plan, err := migration.BuildPlan(ctx, store, migration.Options{
				Tool: Version, Steering: options, Template: forgia.VaultTemplateFS(), Kit: kit,
			})
			if err != nil {
				return emitMigrationError(cmd, asJSON, err)
			}
			result, err := plan.Map()
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			return emitResult(cmd, asJSON, result, func(w io.Writer) { plan.WriteText(w) })
		},
	}
	addSteeringProjectFlags(c, migrationSteeringPrefix)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func newMigrationApplyCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "apply",
		Short: "Apply the migration plan with the given digest",
		Long: `Builds the new managed vault beside the original, exchanges the two atomically,
validates every recovered item in the new vault and keeps the whole original
vault as the sibling directory forgia/. The plan is recomputed first: a plan
digest other than --plan-digest, another vault state or other steering flags
than those of the plan are refused and no content is written. The plan is
recomputed under the vault lock, so such a refusal may leave the lock file
.forgia/.authoring.lock (mode 0600, empty) in a vault that had none.

A run that was interrupted is continued by running the command again with the
same digest. A completed migration answers written: false. While a migration is
not completed every other writer of Forgia is refused in that vault. The
command never runs Git and never uses the network.

Exit codes: 0 applied or already completed, 1 the plan does not enable the
migration or the vault is managed (precondition_failed), 2 usage, 3 conflict
(migration_plan_stale, migration_backup_exists, migration_verify_failed,
migration_original_missing and the other refusals), 4 no vault, policy, format
or I/O failure.`,
		Args: argsRange(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			asJSON := wantJSON(cmd)
			options, err := steeringProjectOptions(cmd, migrationSteeringPrefix)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			digest, _ := cmd.Flags().GetString("plan-digest")
			if digest == "" {
				return emitError(cmd, asJSON, usageErr("--plan-digest is required: run forgia migration plan and pass its plan digest"))
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			store, err := vault.OpenStore(".")
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			defer store.Close()
			// The plan is recomputed with the kit of `forgia migration plan`; the
			// recovered paired items are validated in the new vault with the
			// steering selection that `forgia contract validate` uses.
			kit, err := newKit(store, nil)
			if err != nil {
				return emitError(cmd, asJSON, err)
			}
			result, err := migration.Apply(ctx, store, migration.ApplyOptions{
				Options:    migration.Options{Tool: Version, Steering: options, Template: forgia.VaultTemplateFS(), Kit: kit},
				PlanDigest: digest,
				View:       steeringFor(ctx),
			})
			if err != nil {
				return emitMigrationError(cmd, asJSON, err)
			}
			return emitResult(cmd, asJSON, result.Map(), func(w io.Writer) { result.WriteText(w) })
		},
	}
	c.Flags().String("plan-digest", "", "digest of the plan to apply, as printed by forgia migration plan (required)")
	addSteeringProjectFlags(c, migrationSteeringPrefix)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

// emitMigrationError reports err like emitError. A refusal because the vault
// is managed or already migrated also carries the migration state in its
// detail: state, and for a vault with an entry at the record path also record
// (valid or invalid), backup, completion and, for a valid record, the staging
// name.
func emitMigrationError(cmd *cobra.Command, asJSON bool, err error) error {
	var na *migration.NotApplicableError
	if !errors.As(err, &na) {
		return emitError(cmd, asJSON, err)
	}
	code, msg, details, exit := classify(err)
	for _, d := range details {
		for k, v := range na.State.Details() {
			d[k] = v
		}
	}
	if asJSON {
		body := map[string]any{"code": string(code), "message": msg, "details": details}
		if werr := writeJSONLine(cmd.OutOrStdout(), map[string]any{"ok": false, "error": body}); werr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", werr)
		}
		return &ExitError{Code: exit, Err: err, Reported: true}
	}
	w := cmd.ErrOrStderr()
	fmt.Fprintf(w, "Error: %s\n", msg)
	for _, d := range details {
		fmt.Fprintf(w, "  [%v] %v: %v (repair: %v)\n", d["rule"], d["path"], d["message"], d["repair"])
		fmt.Fprintf(w, "  state: %v\n", d["state"])
		for _, k := range []string{"record", "backup", "completion", "staging"} {
			if v, ok := d[k]; ok {
				fmt.Fprintf(w, "  %s: %v\n", k, v)
			}
		}
	}
	return &ExitError{Code: exit, Err: err, Reported: true}
}
