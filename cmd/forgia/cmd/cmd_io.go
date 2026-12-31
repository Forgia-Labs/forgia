package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/mcp"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// now is the clock of the contract commands; tests replace it. The time is
// read once per command, in UTC, truncated to seconds.
var now = time.Now

func commandTime() time.Time { return now().UTC().Truncate(time.Second) }

const (
	maxContractFileBytes  = 256 << 10
	maxRationaleFileBytes = 1 << 20
)

// Exit codes of the contract surface.
const (
	exitOK           = 0
	exitInvalid      = 1 // validation invalid or precondition_failed
	exitUsage        = 2 // usage, flags, unreadable or unparsable input, invalid_input
	exitConflict     = 3
	exitEnvironment  = 4 // policy, vault, format and I/O failures
	invalidReportFmt = "validation failed: %d error(s) in %d file(s)"
)

// exitCodeFor maps a client-visible error code to the process exit code; the
// MCP code of the same failure and this mapping are tested together.
func exitCodeFor(code vault.ErrorCode) int {
	switch code {
	case vault.CodePreconditionFailed:
		return exitInvalid
	case vault.CodeInvalidInput:
		return exitUsage
	case vault.CodeConflict:
		return exitConflict
	}
	return exitEnvironment
}

// usageErr is an invalid_input error caused by flags or arguments.
func usageErr(format string, a ...any) error {
	return vault.Errorf(vault.CodeInvalidInput, format, a...)
}

// classify returns the code, message and details of err and its exit code.
func classify(err error) (code vault.ErrorCode, msg string, details []map[string]any, exit int) {
	code, msg, details, known := mcp.ErrorBody(err)
	if !known {
		code, msg = vault.CodeIO, err.Error()
	}
	return code, msg, details, exitCodeFor(code)
}

// emitError reports err once: a JSON error line on stdout with --json, else
// "Error: ..." and one line per detail on stderr. It returns the typed exit
// error already marked as reported.
func emitError(cmd *cobra.Command, asJSON bool, err error) error {
	code, msg, details, exit := classify(err)
	if asJSON {
		body := map[string]any{"code": string(code), "message": msg}
		if details != nil {
			body["details"] = details
		}
		if werr := writeJSONLine(cmd.OutOrStdout(), map[string]any{"ok": false, "error": body}); werr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", werr)
		}
		return &ExitError{Code: exit, Err: err, Reported: true}
	}
	w := cmd.ErrOrStderr()
	fmt.Fprintf(w, "Error: %s\n", msg)
	for _, d := range details {
		line := fmt.Sprintf("  [%v] %v: %v", d["rule"], d["path"], d["message"])
		if r, _ := d["repair"].(string); r != "" {
			line += " (repair: " + r + ")"
		}
		fmt.Fprintln(w, line)
	}
	return &ExitError{Code: exit, Err: err, Reported: true}
}

// writeJSONLine prints exactly one canonical JSON line.
func writeJSONLine(w io.Writer, v any) error {
	b, err := contract.CanonicalOf(v)
	if err != nil {
		return fmt.Errorf("encode result: %w", err)
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// emitResult prints a success result: one canonical JSON line with --json,
// else the text rendering.
func emitResult(cmd *cobra.Command, asJSON bool, result map[string]any, text func(w io.Writer)) error {
	return emitOutcome(cmd, asJSON, true, result, text)
}

// emitOutcome prints a result whose "ok" may be false (a validation report that
// found errors); the caller then returns the exit error.
func emitOutcome(cmd *cobra.Command, asJSON, ok bool, result map[string]any, text func(w io.Writer)) error {
	if asJSON {
		if err := writeJSONLine(cmd.OutOrStdout(), map[string]any{"ok": ok, "result": result}); err != nil {
			return emitError(cmd, false, err)
		}
		return nil
	}
	text(cmd.OutOrStdout())
	return nil
}

// surface is the opened project of a contract command.
type surface struct {
	store *vault.Store
	env   contract.Env
	kit   records.Kit // env plus the record schemas, built once
}

func (s *surface) close() { _ = s.store.Close() }

// openSurface opens the project at dir; a vault that is not initialized is
// vault_not_initialized.
func openSurface(ctx context.Context, dir string) (*surface, error) {
	store, err := vault.OpenStore(dir)
	if err != nil {
		return nil, err
	}
	state, err := store.State(ctx)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	if state != vault.VaultPresent {
		_ = store.Close()
		return nil, vault.Errorf(vault.CodeNotInitialized, "vault is not initialized; run forgia init")
	}
	kit, err := newKit(store, steeringFor(ctx))
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	return &surface{store: store, env: kit.Env, kit: kit}, nil
}

// openPairedVault opens the legacy FileVault of dir with the paired source.
// The returned close function releases the Store it opened; call it when the
// vault is no longer used. On error nothing stays open and the function is nil.
func openPairedVault(dir string) (vault.Vault, func(), error) {
	if _, err := vault.Open(dir); err != nil {
		return nil, nil, err
	}
	store, err := vault.OpenStore(dir)
	if err != nil {
		return nil, nil, err
	}
	// No steering view: the paired source only lists contracts and their
	// status; it never records a recheck or shows an attempt.
	kit, err := newKit(store, nil)
	if err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	v, err := vault.OpenWithPaired(dir, contract.NewPairedSource(store, kit.Env))
	if err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	return v, func() { _ = store.Close() }, nil
}

// readLimited reads a file or stdin ("-") with a size bound; os.Open is used
// on purpose: contract inputs are user files outside the vault.
func readLimited(in io.Reader, name string, max int64) ([]byte, error) {
	var r io.Reader = in
	if name != "-" {
		f, err := os.Open(name)
		if err != nil {
			return nil, usageErr("cannot read %s", name)
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, usageErr("cannot read %s", name)
	}
	if int64(len(b)) > max {
		return nil, usageErr("%s exceeds the %d byte limit", name, max)
	}
	return b, nil
}

// readStrictObject reads the contract input and parses it strictly (duplicate
// keys, non-integers and invalid JSON are refused here, exit 2).
func readStrictObject(in io.Reader, name string) (contract.Input, error) {
	b, err := readLimited(in, name, maxContractFileBytes)
	if err != nil {
		return nil, err
	}
	tree, perr := contract.ParseStrict(b)
	if perr != nil {
		var pe *contract.ParseError
		if errors.As(perr, &pe) {
			return nil, usageErr("the contract input is not strict JSON: %s", pe.Error())
		}
		return nil, usageErr("the contract input is not strict JSON")
	}
	if tree.Kind != contract.KindObject {
		return nil, usageErr("the contract input must be a JSON object")
	}
	return contract.Input(b), nil
}

// actorFlags adds the actor flags of a mutating command.
func actorFlags(c *cobra.Command) {
	c.Flags().String("actor", "", "name of the acting person, agent or service (required)")
	c.Flags().String("actor-kind", "human", "actor kind: human, agent or service")
	c.Flags().String("model", "", "actor model")
	c.Flags().String("harness", "", "actor harness")
	c.Flags().String("session", "", "actor session")
}

func readActor(cmd *cobra.Command) (contract.Actor, error) {
	f := cmd.Flags()
	name, _ := f.GetString("actor")
	if name == "" {
		return contract.Actor{}, usageErr("--actor is required")
	}
	kind, _ := f.GetString("actor-kind")
	if kind != "human" && kind != "agent" && kind != "service" {
		return contract.Actor{}, usageErr("--actor-kind must be human, agent or service")
	}
	a := contract.Actor{Kind: kind, Name: name}
	a.Model, _ = f.GetString("model")
	a.Harness, _ = f.GetString("harness")
	a.Session, _ = f.GetString("session")
	return a, nil
}

// refFromArgs builds the reference from <FD> [<SDD>].
func refFromArgs(args []string) (contract.Ref, error) {
	var ref contract.Ref
	switch len(args) {
	case 1:
		ref = contract.Ref{Kind: vault.DocFD, FD: args[0]}
	case 2:
		ref = contract.Ref{Kind: vault.DocSDD, FD: args[0], SDD: args[1]}
	default:
		return ref, usageErr("expected <FD> or <FD> <SDD>")
	}
	return ref, ref.Validate()
}

// jsonFlag adds --json to a command.
func jsonFlag(c *cobra.Command) {
	c.Flags().Bool("json", false, "print exactly one canonical JSON line on stdout")
}

func wantJSON(cmd *cobra.Command) bool {
	b, _ := cmd.Flags().GetBool("json")
	return b
}

// usageFuncs makes flag and argument errors of a contract command exit 2.
func usageFuncs(c *cobra.Command) {
	c.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return emitError(cmd, wantJSON(cmd), usageErr("%v", err))
	})
}

// argsRange validates the positional arguments; a violation is a usage error.
func argsRange(min, max int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < min || len(args) > max {
			return emitError(cmd, wantJSON(cmd), usageErr("accepts %s argument(s), received %d", rangeText(min, max), len(args)))
		}
		return nil
	}
}

func rangeText(min, max int) string {
	if min == max {
		return fmt.Sprint(min)
	}
	return fmt.Sprintf("%d to %d", min, max)
}

// str returns a string member of a result map ("" when absent).
func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func statusText(m map[string]any) string {
	st, _ := m["status"].(map[string]any)
	out, _ := st["value"].(string)
	if flags, _ := st["flags"].([]string); len(flags) > 0 {
		out += " [" + strings.Join(flags, ", ") + "]"
	}
	return out
}

func refLabel(m map[string]any) string {
	if fd := str(m, "fd"); fd != "" {
		return fd + "/" + str(m, "id")
	}
	return str(m, "id")
}
