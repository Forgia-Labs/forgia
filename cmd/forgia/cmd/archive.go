package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/archive"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/vault"
)

func init() {
	rootCmd.AddCommand(newArchiveCmd())
}

// Bounds of --lock-wait.
const (
	minLockWait     = 100 * time.Millisecond
	maxLockWait     = archive.LockWait
	defaultLockWait = archive.LockWait
)

func newArchiveCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "archive",
		Short: "Pack, verify, locate, extract and recover archived FDs and SDDs",
		Long: `Archived FDs and SDDs live in digest-verified ZIP packs under .forgia/archive/
with a catalog of item revisions and release indexes. Every command supports
--json (exactly one canonical JSON line on stdout).

Exit codes: 0 success, 1 precondition failed or archive corruption, 2 usage or
invalid input (including an unknown item), 3 conflict (lock wait expired,
catalog or release conflict), 4 policy, vault, platform or I/O failure.`,
	}
	c.AddCommand(newArchivePackCmd(), newArchiveVerifyCmd(), newArchiveResolveCmd(), newArchiveExtractCmd(),
		newArchiveRecoverCmd(), newArchiveRepackCmd(), newArchiveReleaseCmd())
	return c
}

// archiveKit builds the archive Kit of one command (the validators of the
// project, the archive schemas, the crash hook of a tagged build) and a context
// for it. A positive lockWait bounds only the wait for the archive lock: a timer
// cancels the context unless the lock was taken first (the library reports the
// archive.begin event once it holds the lock), so a long transaction is never
// cut by the wait.
func archiveKit(ctx context.Context, store *vault.Store, lockWait time.Duration) (archive.Kit, context.Context, context.CancelFunc, error) {
	k, kctx, cancel, _, err := archiveKitWait(ctx, store, lockWait, true)
	return k, kctx, cancel, err
}

// lockWaitGuard decides, once, whether the lock wait ended before the archive
// lock was taken. The timer callback and the archive.begin hook share one
// mutex, so exactly one of them wins: a timer that fires after the lock was
// taken does nothing, and a hook that runs after the timer fired cannot undo
// the expiry.
type lockWaitGuard struct {
	mu       sync.Mutex
	acquired bool
	expired  bool
	cancel   context.CancelFunc
	timer    *time.Timer
}

// fire is the timer callback: it cancels the command only when the lock is
// not yet held.
func (g *lockWaitGuard) fire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.acquired {
		return
	}
	g.expired = true
	g.cancel()
}

// acquire is the archive.begin hook: from here on the wait cannot expire.
func (g *lockWaitGuard) acquire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.acquired = true
	if g.timer != nil {
		g.timer.Stop()
	}
}

// waitExpired reports whether the wait ended before the lock was taken.
func (g *lockWaitGuard) waitExpired() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.expired
}

// archiveKitWait is archiveKit with the wait verdict: expired reports whether
// the lock wait timer cut the run before the lock was taken (an interrupt of
// the parent context does not count). armed false (a command that may run
// without the lock, such as verify on a platform without it) builds no timer.
func archiveKitWait(ctx context.Context, store *vault.Store, lockWait time.Duration, armed bool) (archive.Kit, context.Context, context.CancelFunc, func() bool, error) {
	never := func() bool { return false }
	// No steering view: the archive verifies and packs records; it never
	// records a recheck and derives no steering status.
	rk, err := newKit(store, nil)
	if err != nil {
		return archive.Kit{}, ctx, func() {}, never, err
	}
	asc, err := archiveSchemas()
	if err != nil {
		return archive.Kit{}, ctx, func() {}, never, err
	}
	k := archive.Kit{Records: rk, Schemas: asc, Step: archiveStepHook()}
	ctx, cancel := context.WithCancel(ctx)
	if lockWait <= 0 || !armed {
		return k, ctx, cancel, never, nil
	}
	g := &lockWaitGuard{cancel: cancel}
	g.timer = time.AfterFunc(lockWait, g.fire)
	k.Trace = func(e archive.Event) {
		if e.Op == "archive.begin" {
			g.acquire()
		}
	}
	return k, ctx, func() { g.timer.Stop(); cancel() }, g.waitExpired, nil
}

// lockWaitFlag adds --lock-wait.
func lockWaitFlag(c *cobra.Command) {
	c.Flags().Duration("lock-wait", defaultLockWait, "how long to wait for the archive lock (100ms to 15s)")
}

func readLockWait(cmd *cobra.Command) (time.Duration, error) {
	d, _ := cmd.Flags().GetDuration("lock-wait")
	if d < minLockWait || d > maxLockWait {
		return 0, usageErr("--lock-wait must be between %s and %s", minLockWait, maxLockWait)
	}
	return d, nil
}

// archiveOutcome is the result of an archive command: the JSON result, its text
// rendering and, when the report itself says the check failed, the failure that
// sets exit 1 after the report was printed.
type archiveOutcome struct {
	result map[string]any
	text   func(io.Writer)
	fail   error
}

type archiveFn func(ctx context.Context, store *vault.Store, k archive.Kit, now time.Time) (archiveOutcome, error)

// runArchive opens the project, builds the Kit, runs fn and prints once. locks
// is true for the commands that take the archive lock and accept --lock-wait.
func runArchive(cmd *cobra.Command, locks bool, fn archiveFn) error {
	asJSON := wantJSON(cmd)
	var wait time.Duration
	if locks {
		w, err := readLockWait(cmd)
		if err != nil {
			return emitError(cmd, asJSON, err)
		}
		wait = w
	}
	// verify runs unlocked, and never reports archive.begin, where the platform
	// has no archive lock: a wait timer would then cut a healthy run.
	armed := lockWaitArmed(cmd.Name())
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	store, err := vault.OpenStore(".")
	if err != nil {
		return emitError(cmd, asJSON, err)
	}
	defer store.Close()
	state, err := store.State(ctx)
	if err != nil {
		return emitError(cmd, asJSON, err)
	}
	if state != vault.VaultPresent {
		return emitError(cmd, asJSON, vault.Errorf(vault.CodeNotInitialized, "vault is not initialized; run forgia init"))
	}
	k, kctx, cancel, expired, err := archiveKitWait(ctx, store, wait, armed)
	if err != nil {
		return emitError(cmd, asJSON, err)
	}
	defer cancel()
	out, err := fn(kctx, store, k, commandTime())
	if err != nil {
		return emitError(cmd, asJSON, archiveFail(err, locks && expired()))
	}
	if rerr := emitOutcome(cmd, asJSON, out.fail == nil, out.result, out.text); rerr != nil {
		return rerr
	}
	if out.fail != nil {
		if !asJSON {
			fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", out.fail)
		}
		return &ExitError{Code: exitInvalid, Err: out.fail, Reported: true}
	}
	return nil
}

// printIssues writes one line per issue.
func printIssues(w io.Writer, label string, is []contract.Issue) {
	for _, i := range is {
		line := fmt.Sprintf("%s [%s] %s: %s", label, i.Rule, i.Path, i.Message)
		if i.Repair != "" {
			line += " (repair: " + i.Repair + ")"
		}
		fmt.Fprintln(w, line)
	}
}

// --- pack ---

func newArchivePackCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "pack [fd:FD-x|sdd:FD-x/SDD-y|legacy-fd:FD-x ...]",
		Short: "Archive finished FDs and SDDs into a pack (--all for every packable item, --prune to remove the active files)",
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			all, _ := cmd.Flags().GetBool("all")
			prune, _ := cmd.Flags().GetBool("prune")
			switch {
			case all && len(args) > 0:
				return emitError(cmd, asJSON, usageErr("name identities or --all, not both"))
			case !all && len(args) == 0:
				return emitError(cmd, asJSON, usageErr("name at least one identity or use --all"))
			}
			for _, a := range args {
				id, err := archive.ParseIdentity(a)
				if err != nil {
					return emitError(cmd, asJSON, err)
				}
				if id.Revision != "" {
					return emitError(cmd, asJSON, usageErr("pack takes identities without @revision: %s", a))
				}
			}
			return runArchive(cmd, true, func(ctx context.Context, store *vault.Store, k archive.Kit, now time.Time) (archiveOutcome, error) {
				res, err := archive.Pack(ctx, store, k, archive.PackRequest{Identities: args, All: all, Prune: prune, Now: now})
				if err != nil {
					return archiveOutcome{}, err
				}
				return archiveOutcome{result: archive.PackView(res), text: func(w io.Writer) { packText(w, res) }}, nil
			})
		},
	}
	c.Flags().Bool("all", false, "pack every packable item (blocked items are listed as skipped)")
	c.Flags().Bool("prune", false, "remove the active files after the pack was verified")
	lockWaitFlag(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func packText(w io.Writer, res *archive.PackResult) {
	if !res.Written && len(res.Items) == 0 {
		fmt.Fprintln(w, "nothing to archive")
	}
	pruned := 0
	for _, it := range res.Items {
		verb := map[string]string{"new": "packed", "catalogued": "catalogued", "restore": "restored"}[it.Action]
		if verb == "" {
			verb = it.Action
		}
		fmt.Fprintf(w, "%s %s@%s sequence %d -> %s\n", verb, it.Identity, it.ItemRevision, it.Sequence, it.Pack)
		if it.Pruned {
			pruned++
		}
	}
	for _, s := range res.Skipped {
		fmt.Fprintf(w, "skipped %s: %d blocker(s)\n", s.Identity, len(s.Blockers))
		printIssues(w, "  blocker", s.Blockers)
	}
	if res.Prune {
		fmt.Fprintf(w, "pruned %d item(s)\n", pruned)
	}
	printIssues(w, "warning", res.Warnings)
}

// --- verify ---

func newArchiveVerifyCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "verify",
		Short: "Verify packs, indexes, catalog, releases and journals (--deep decompresses every member)",
		Args:  argsRange(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			deep, _ := cmd.Flags().GetBool("deep")
			return runArchive(cmd, true, func(ctx context.Context, store *vault.Store, k archive.Kit, _ time.Time) (archiveOutcome, error) {
				rep, err := archive.Verify(ctx, store, k, archive.VerifyRequest{Deep: deep})
				if err != nil {
					return archiveOutcome{}, err
				}
				out := archiveOutcome{result: archive.VerifyView(rep), text: func(w io.Writer) {
					for _, i := range rep.Issues {
						line := fmt.Sprintf("%s [%s] %s: %s", i.Severity, i.Rule, i.Path, i.Message)
						if i.Repair != "" {
							line += " (repair: " + i.Repair + ")"
						}
						fmt.Fprintln(w, line)
					}
					c := rep.Counts
					fmt.Fprintf(w, "verified: %v (%d packs, %d indexes, %d items, %d releases)\n", rep.Verified, c.Packs, c.Indexes, c.Items, c.Releases)
				}}
				if !rep.Verified {
					out.fail = fmt.Errorf("archive verification failed: %d error(s)", countErrors(rep.Issues))
				}
				return out, nil
			})
		},
	}
	c.Flags().Bool("deep", false, "hash every pack and decompress every member")
	lockWaitFlag(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func countErrors(is []contract.Issue) int {
	n := 0
	for _, i := range is {
		if i.Severity == contract.SeverityError {
			n++
		}
	}
	return n
}

// --- resolve ---

func newArchiveResolveCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "resolve <identity[@revision]> | --release NAME",
		Short: "Locate an archived item (or every item of a release) and list its files",
		Args:  argsRange(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			release, _ := cmd.Flags().GetString("release")
			if (release == "") == (len(args) == 0) {
				return emitError(cmd, asJSON, usageErr("give an identity or --release NAME, not both and not neither"))
			}
			if len(args) == 1 {
				if _, err := archive.ParseIdentity(args[0]); err != nil {
					return emitError(cmd, asJSON, err)
				}
			}
			return runArchive(cmd, false, func(ctx context.Context, store *vault.Store, k archive.Kit, _ time.Time) (archiveOutcome, error) {
				rs := archive.NewResolver(store, k)
				if release != "" {
					rr, err := rs.Release(ctx, release)
					if err != nil {
						return archiveOutcome{}, err
					}
					v := mcp.ReleaseResolvedView(rr, rs.Warnings())
					return archiveOutcome{result: v, text: func(w io.Writer) {
						fmt.Fprintf(w, "release %s: %d item(s)\n", rr.Release, len(rr.Items))
						for _, it := range rr.Items {
							fmt.Fprintf(w, "  %s@%s (%d files)\n", it.Identity, it.ItemRevision, len(it.Files))
						}
						printIssues(w, "warning", rs.Warnings())
					}}, nil
				}
				it, err := rs.Item(ctx, args[0])
				if err != nil {
					return archiveOutcome{}, mcp.ResolveFailure(err)
				}
				l, err := rs.Locate(ctx, it)
				if err != nil {
					return archiveOutcome{}, err
				}
				warns := rs.Warnings()
				return archiveOutcome{result: archive.ResolveView(l, warns), text: func(w io.Writer) {
					fmt.Fprintf(w, "%s@%s terminal=%s sequence=%d archived_at=%s\n", it.Identity, it.ItemRevision, it.Terminal, it.Sequence, it.ArchivedAt)
					for _, f := range l.Files {
						fmt.Fprintf(w, "  %s  %s  %d  %s  %s\n", f.LogicalPath, f.SHA256, f.Size, f.Pack, f.Member)
					}
					printIssues(w, "warning", warns)
				}}, nil
			})
		},
	}
	c.Flags().String("release", "", "resolve every item of the named release")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

// --- extract ---

func newArchiveExtractCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "extract <identity@revision> --to DIR | --release NAME --to DIR",
		Short: "Write an archived item revision (or a release) below a new directory outside the vault",
		Args:  argsRange(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			release, _ := cmd.Flags().GetString("release")
			to, _ := cmd.Flags().GetString("to")
			if (release == "") == (len(args) == 0) {
				return emitError(cmd, asJSON, usageErr("give identity@revision or --release NAME, not both and not neither"))
			}
			if to == "" {
				return emitError(cmd, asJSON, usageErr("--to is required"))
			}
			if len(args) == 1 {
				id, err := archive.ParseIdentity(args[0])
				if err != nil {
					return emitError(cmd, asJSON, err)
				}
				if id.Revision == "" {
					return emitError(cmd, asJSON, usageErr("extract needs identity@revision; 'forgia archive resolve %s' prints the revision", args[0]))
				}
			}
			abs, err := filepath.Abs(to)
			if err != nil {
				return emitError(cmd, asJSON, usageErr("cannot resolve --to"))
			}
			ref := ""
			if len(args) == 1 {
				ref = args[0]
			}
			return runArchive(cmd, false, func(ctx context.Context, store *vault.Store, k archive.Kit, _ time.Time) (archiveOutcome, error) {
				res, err := archive.Extract(ctx, store, k, archive.ExtractRequest{Ref: ref, Release: release, To: abs})
				if err != nil {
					return archiveOutcome{}, err
				}
				v := map[string]any{"to": res.Dir, "layout": "<item_revision>/<logical_path>", "items": res.Items, "files": res.Files, "bytes": res.Bytes}
				return archiveOutcome{result: v, text: func(w io.Writer) {
					dest := res.Dir
					if id, err := archive.ParseIdentity(ref); err == nil && id.Revision != "" {
						dest = filepath.Join(res.Dir, id.Revision) + string(os.PathSeparator)
					}
					fmt.Fprintf(w, "%d files, %d bytes -> %s\n", res.Files, res.Bytes, dest)
				}}, nil
			})
		},
	}
	c.Flags().String("to", "", "new directory to write (required; relative paths are made absolute)")
	c.Flags().String("release", "", "extract every item of the named release")
	jsonFlag(c)
	usageFuncs(c)
	return c
}

// --- recover ---

func newArchiveRecoverCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "recover",
		Short: "Finish or abort interrupted archive transactions and sweep leftovers",
		Args:  argsRange(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runArchive(cmd, true, func(ctx context.Context, store *vault.Store, k archive.Kit, now time.Time) (archiveOutcome, error) {
				rep, err := archive.Recover(ctx, store, k, archive.RecoverRequest{Now: now})
				if err != nil {
					return archiveOutcome{}, err
				}
				out := archiveOutcome{result: archive.RecoverView(rep), text: func(w io.Writer) {
					for _, j := range rep.Journals {
						fmt.Fprintf(w, "journal %s: %s -> %s [%s]\n", j.Txn, j.From, j.To, strings.Join(j.Actions, ", "))
					}
					for _, o := range rep.Orphans {
						fmt.Fprintf(w, "orphan %s: %s %s\n", o.Path, o.Action, o.To)
					}
					printIssues(w, "warning", rep.Warnings)
					if len(rep.Journals) == 0 && len(rep.Orphans) == 0 {
						fmt.Fprintln(w, "nothing to recover")
					}
				}}
				if recoverIncomplete(rep) {
					out.fail = fmt.Errorf("recovery is incomplete: a journal is corrupt or unfinished, or a sweep was skipped")
				}
				return out, nil
			})
		},
	}
	lockWaitFlag(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func recoverIncomplete(rep *archive.RecoverReport) bool {
	for _, j := range rep.Journals {
		if j.To != "done" && j.To != "aborted" {
			return true
		}
	}
	for _, w := range rep.Warnings {
		if w.Rule == "journal_corrupt" || w.Rule == "sweep_skipped" {
			return true
		}
	}
	return false
}

// --- repack ---

func newArchiveRepackCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "repack <pack-YYYYMMDD-xxxxxxxx ...> | --all",
		Short: "Rebuild packs into fewer or smaller ones; the sources move to retired/ and are never deleted",
		RunE: func(cmd *cobra.Command, args []string) error {
			asJSON := wantJSON(cmd)
			all, _ := cmd.Flags().GetBool("all")
			switch {
			case all && len(args) > 0:
				return emitError(cmd, asJSON, usageErr("name packs or --all, not both"))
			case !all && len(args) == 0:
				return emitError(cmd, asJSON, usageErr("name at least one pack or use --all"))
			}
			for _, a := range args {
				if !archive.ValidPackName(a) {
					return emitError(cmd, asJSON, usageErr("%q is not a pack name (pack-YYYYMMDD-xxxxxxxx)", a))
				}
			}
			return runArchive(cmd, true, func(ctx context.Context, store *vault.Store, k archive.Kit, now time.Time) (archiveOutcome, error) {
				res, err := archive.Repack(ctx, store, k, archive.RepackRequest{Packs: args, All: all, Now: now})
				if err != nil {
					return archiveOutcome{}, err
				}
				return archiveOutcome{result: archive.RepackView(res), text: func(w io.Writer) {
					if !res.Written {
						fmt.Fprintln(w, "nothing to do")
						return
					}
					fmt.Fprintf(w, "repack %s: %s -> %s\n", res.Txn, strings.Join(res.Sources, ", "), packNames(res.Packs))
					for _, n := range res.Notes {
						fmt.Fprintf(w, "note: %s\n", n)
					}
				}}, nil
			})
		},
	}
	c.Flags().Bool("all", false, "repack every pack")
	lockWaitFlag(c)
	jsonFlag(c)
	usageFuncs(c)
	return c
}

func packNames(ps []archive.PackInfo) string {
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

// lockWaitArmed says whether the lock-wait timer is armed for a command: not for
// verify where it runs unlocked.
func lockWaitArmed(name string) bool { return !(name == "verify" && !archiveLockSupported()) }

// archiveLockSupported mirrors the platforms where the library takes the
// archive lock (the others run verify unlocked). A variable so a test can
// exercise the unlocked path anywhere.
var archiveLockSupported = func() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }
