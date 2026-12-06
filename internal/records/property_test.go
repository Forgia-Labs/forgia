package records

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// ---- serialization variants ----

// serialize writes v as JSON with the given key order and whitespace and, when
// ascii is set, every non-ASCII rune as \u escapes.
func serialize(v any, reverse, indent, ascii bool) []byte {
	var b bytes.Buffer
	var w func(v any, depth int)
	nl := func(depth int) {
		if indent {
			b.WriteString("\n" + strings.Repeat("  ", depth))
		}
	}
	str := func(s string) {
		b.WriteByte('"')
		for _, r := range s {
			switch {
			case r == '"':
				b.WriteString(`\"`)
			case r == '\\':
				b.WriteString(`\\`)
			case r == '\n':
				b.WriteString(`\n`)
			case r == '\t':
				b.WriteString(`\t`)
			case r == '\r':
				b.WriteString(`\r`)
			case r < 0x20:
				fmt.Fprintf(&b, `\u%04x`, r)
			case r > 127 && ascii:
				if r > 0xffff {
					a, c := utf16.EncodeRune(r)
					fmt.Fprintf(&b, `\u%04x\u%04x`, a, c)
				} else {
					fmt.Fprintf(&b, `\u%04x`, r)
				}
			default:
				b.WriteRune(r)
			}
		}
		b.WriteByte('"')
	}
	w = func(v any, depth int) {
		switch x := v.(type) {
		case obj:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if reverse {
				for i, j := 0, len(keys)-1; i < j; i, j = i+1, j-1 {
					keys[i], keys[j] = keys[j], keys[i]
				}
			}
			b.WriteByte('{')
			for i, k := range keys {
				if i > 0 {
					b.WriteByte(',')
				}
				nl(depth + 1)
				str(k)
				b.WriteString(": ")
				w(x[k], depth+1)
			}
			if len(keys) > 0 {
				nl(depth)
			}
			b.WriteByte('}')
		case []any:
			b.WriteByte('[')
			for i, e := range x {
				if i > 0 {
					b.WriteByte(',')
				}
				nl(depth + 1)
				w(e, depth+1)
			}
			if len(x) > 0 {
				nl(depth)
			}
			b.WriteByte(']')
		case string:
			str(x)
		case bool:
			b.WriteString(strconv.FormatBool(x))
		case int:
			b.WriteString(strconv.Itoa(x))
		case json.Number:
			b.WriteString(string(x))
		case nil:
			b.WriteString("null")
		default:
			panic(fmt.Sprintf("serialize %T", v))
		}
	}
	w(v, 0)
	return b.Bytes()
}

// ---- generators ----

var alphabet = []string{"alpha", "Beta", " gamma ", "é", "日本語", "\"q\"", "<b>", "a&b", "back\\slash", "line\nbreak", "tab\t", "ünï", "😀", "x", "0", "{}", "[1,2]", "---", "# h"}

func rtext(r *rand.Rand) string {
	n := 1 + r.Intn(4)
	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.WriteString(alphabet[r.Intn(len(alphabet))])
	}
	s := sb.String()
	if strings.TrimSpace(s) == "" {
		s = "t"
	}
	return s
}

func rhex(r *rand.Rand) string {
	const h = "0123456789abcdef"
	b := make([]byte, 64)
	for i := range b {
		b[i] = h[r.Intn(16)]
	}
	return string(b)
}

func pick(r *rand.Rand, v ...string) string { return v[r.Intn(len(v))] }

func ractor(r *rand.Rand) obj {
	a := obj{"kind": pick(r, "human", "agent", "service"), "name": "n" + strconv.Itoa(r.Intn(1000))}
	if r.Intn(2) == 0 {
		a["model"] = "m" + strconv.Itoa(r.Intn(100))
	}
	if r.Intn(2) == 0 {
		a["harness"] = "é harness"
	}
	if r.Intn(3) == 0 {
		a["session"] = "s" + strconv.Itoa(r.Intn(100))
	}
	return a
}

func rcode(r *rand.Rand) obj {
	if r.Intn(4) == 0 {
		return obj{"vcs": "none", "commit": "", "dirty": r.Intn(2) == 0}
	}
	return obj{"vcs": "git", "commit": rhex(r)[:7+r.Intn(20)], "dirty": r.Intn(2) == 0}
}

func rlist(r *rand.Rand, max int, f func(i int) any) []any {
	n := r.Intn(max + 1)
	out := make([]any, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, f(i))
	}
	return out
}

func genPayload(r *rand.Rand, k Kind, attempt string) obj {
	switch k {
	case KindAttempt:
		p := obj{"attempt": attempt, "contract_revision": rhex(r), "actor": ractor(r)}
		if r.Intn(2) == 0 {
			p["bundle_sha256"] = rhex(r)
		}
		if r.Intn(2) == 0 {
			p["supersedes"] = "prev-" + strconv.Itoa(r.Intn(50))
		}
		return p
	case KindReport:
		return obj{
			"attempt": attempt, "contract_revision": rhex(r), "actor": ractor(r), "outcome": pick(r, "delivered", "failed", "blocked"),
			"code_revision": rcode(r),
			"changes": rlist(r, 3, func(i int) any {
				c := obj{"path": "dir/f" + strconv.Itoa(i) + "é.go", "change": pick(r, "added", "modified", "deleted")}
				if r.Intn(2) == 0 {
					c["sha256"] = rhex(r)
				}
				return c
			}),
			"environment": obj{"os": rtext(r), "arch": "arm64", "toolchains": rlist(r, 2, func(int) any { return obj{"name": rtext(r), "version": "1." + strconv.Itoa(r.Intn(30))} })},
			"tests": rlist(r, 3, func(i int) any {
				return obj{"id": "T-" + strconv.Itoa(i), "command": rtext(r), "result": pick(r, "pass", "fail", "not-run"), "evidence": rtext(r)}
			}),
			"criteria": rlist(r, 2, func(i int) any {
				return obj{"id": "AC-" + strconv.Itoa(i+1), "claim": pick(r, "met", "not-met", "not-verified"), "evidence": rtext(r)}
			}),
			"decisions":        rlist(r, 2, func(int) any { return obj{"what": rtext(r), "why": rtext(r)} }),
			"missing_evidence": rlist(r, 2, func(int) any { return rtext(r) }),
			"deviations":       rlist(r, 2, func(int) any { return rtext(r) }),
			"problems":         rlist(r, 2, func(int) any { return rtext(r) }),
			"escalations": rlist(r, 2, func(int) any {
				return obj{"when": rtext(r), "route": pick(r, "executor", "designer", "human"), "status": pick(r, "raised", "resolved")}
			}),
			// artifact files do not exist: a retry must not hash them
			"artifacts": rlist(r, 2, func(i int) any {
				if r.Intn(2) == 0 {
					return obj{"uri": "https://example.org/a/" + strconv.Itoa(i), "sha256": rhex(r), "description": rtext(r)}
				}
				return obj{"path": "gone/artifact" + strconv.Itoa(i) + ".log", "sha256": rhex(r), "description": rtext(r)}
			}),
		}
	case KindReview:
		return obj{
			"attempt": attempt, "round": 1 + r.Intn(99), "actor": ractor(r),
			"reviewed": obj{"contract_revision": rhex(r), "code_revision": rcode(r), "report_sha256": rhex(r)},
			"verdict":  pick(r, "accept", "changes-required", "reject"),
			"criteria": rlist(r, 2, func(i int) any {
				return obj{"id": "AC-" + strconv.Itoa(i+1), "verdict": pick(r, "met", "not-met", "not-verified"), "evidence": rtext(r)}
			}),
			"tests_rerun": rlist(r, 2, func(i int) any {
				return obj{"id": "T-" + strconv.Itoa(i), "command": rtext(r), "result": pick(r, "pass", "fail", "not-run"), "evidence": rtext(r)}
			}),
			"findings": rlist(r, 3, func(i int) any {
				f := obj{"severity": pick(r, "blocker", "major", "minor", "note"), "text": rtext(r)}
				if r.Intn(2) == 0 {
					f["path"] = "denied/never/read" + strconv.Itoa(i)
				}
				return f
			}),
			"independence": obj{"statement": rtext(r)},
		}
	case KindDecision:
		return obj{"attempt": attempt, "decision": pick(r, "accepted", "rejected"), "actor": ractor(r), "human_approval": r.Intn(2) == 0,
			"reason": pick(r, "", rtext(r)), "reviewed_rounds": r.Intn(100)}
	}
	return obj{"attempt": attempt, "decision_sha256": rhex(r), "contract_revision": rhex(r), "actor": ractor(r),
		"retrospective": obj{"worked": pick(r, "", rtext(r)), "didnt_work": pick(r, "", rtext(r)), "suggestions": rtext(r)}}
}

// leaves lists the paths of every leaf of a payload.
func leaves(v any, path []string, out *[][]string) {
	switch x := v.(type) {
	case obj:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			leaves(x[k], append(append([]string{}, path...), k), out)
		}
	case []any:
		for i, e := range x {
			leaves(e, append(append([]string{}, path...), strconv.Itoa(i)), out)
		}
	default:
		*out = append(*out, path)
	}
}

func setAt(root obj, path []string, val any) {
	var cur any = root
	for i, tok := range path {
		last := i == len(path)-1
		switch c := cur.(type) {
		case obj:
			if last {
				c[tok] = val
				return
			}
			cur = c[tok]
		case []any:
			n, _ := strconv.Atoi(tok)
			if last {
				c[n] = val
				return
			}
			cur = c[n]
		}
	}
}

func getAt(root obj, path []string) any {
	var cur any = root
	for _, tok := range path {
		switch c := cur.(type) {
		case obj:
			cur = c[tok]
		case []any:
			n, _ := strconv.Atoi(tok)
			cur = c[n]
		}
	}
	return cur
}

var enumCandidates = []string{"delivered", "failed", "blocked", "accepted", "rejected", "accept", "changes-required", "reject", "met", "not-met",
	"not-verified", "pass", "fail", "not-run", "added", "modified", "deleted", "executor", "designer", "human", "raised", "resolved",
	"blocker", "major", "minor", "note", "git", "none", "agent", "service"}

// mutateLeaf returns a schema-valid payload that differs from base in exactly
// the leaf at path, or false when no valid alternative exists.
func mutateLeaf(t testing.TB, sc *Schemas, k Kind, base obj, path []string) (obj, bool) {
	cur := getAt(base, path)
	var cands []any
	switch x := cur.(type) {
	case string:
		cands = append(cands, x+"x", "x"+x, strings.ToUpper(x))
		if len(x) == 64 {
			c := "0"
			if x[0] == '0' {
				c = "1"
			}
			cands = append([]any{c + x[1:]}, cands...)
		}
		for _, e := range enumCandidates {
			cands = append(cands, e)
		}
		cands = append(cands, "other-id", "AC-2", "T-2")
	case bool:
		cands = []any{!x}
	case json.Number:
		n, _ := strconv.Atoi(string(x))
		cands = []any{json.Number(strconv.Itoa(n + 1)), json.Number(strconv.Itoa(n - 1))}
	case int:
		cands = []any{x + 1, x - 1}
	}
	for _, c := range cands {
		if fmt.Sprint(c) == fmt.Sprint(cur) {
			continue
		}
		m := clone(base)
		setAt(m, path, c)
		tr, err := contract.ParseStrict(mustMarshal(t, m))
		if err != nil {
			continue
		}
		if is := sc.ValidatePayload(k, tr); len(is) == 0 {
			return m, true
		}
	}
	return nil, false
}

// ---- the property test ----

type propKind struct {
	kind Kind
	// target is the project-relative file of a payload
	target func(p obj) string
	// forged writes the stored record directly (bypassing every guard)
	extra func(r *rand.Rand) map[string]any
	call  func(w *world, p obj, raw []byte) (*Result, error)
	skip  map[string]bool // leaf paths that move the target file
}

func (w *world) rawOp(fn func(context.Context, *vault.Tx, Kit, PayloadRequest) (*Result, error), raw []byte) (*Result, error) {
	var res *Result
	err := w.lock(func(tx *vault.Tx) error {
		var err error
		res, err = fn(context.Background(), tx, w.k, PayloadRequest{FD: testFD, SDD: sdd1, Payload: raw, Now: w.now()})
		return err
	})
	return res, err
}

func (w *world) openFromPayload(p obj) (*Result, error) {
	a := contract.Actor{}
	am := p["actor"].(obj)
	a.Kind, a.Name = am["kind"].(string), am["name"].(string)
	a.Model, _ = am["model"].(string)
	a.Harness, _ = am["harness"].(string)
	a.Session, _ = am["session"].(string)
	var res *Result
	err := w.lock(func(tx *vault.Tx) error {
		var err error
		bs, _ := p["bundle_sha256"].(string)
		sp, _ := p["supersedes"].(string)
		res, err = Open(context.Background(), tx, w.k, OpenRequest{FD: testFD, SDD: sdd1, Attempt: p["attempt"].(string),
			ContractRevision: p["contract_revision"].(string), BundleSHA256: bs, Supersedes: sp, Actor: a, Now: w.now()})
		return err
	})
	return res, err
}

func TestIdempotencyProperty(t *testing.T) {
	const perKind = 1000
	kinds := []propKind{
		{kind: KindAttempt, target: func(p obj) string { return attemptDir(testFD, sdd1, p["attempt"].(string)) + "/attempt.json" },
			extra: func(r *rand.Rand) map[string]any {
				return map[string]any{"sequence": 1 + r.Intn(5), "consumed": Consumed{ContractRevision: rhex(r), FDContractRevision: rhex(r), BundleSHA256: rhex(r), Files: []FileDigest{}}}
			},
			call: func(w *world, p obj, raw []byte) (*Result, error) { return w.openFromPayload(p) },
			skip: map[string]bool{"attempt": true}},
		{kind: KindReport, target: func(p obj) string { return attemptDir(testFD, sdd1, p["attempt"].(string)) + "/executor-report.json" },
			call: func(w *world, p obj, raw []byte) (*Result, error) { return w.rawOp(Report, raw) }, skip: map[string]bool{"attempt": true}},
		{kind: KindReview, target: func(p obj) string {
			n, _ := strconv.Atoi(fmt.Sprint(p["round"]))
			return attemptDir(testFD, sdd1, p["attempt"].(string)) + "/" + ReviewFile(n)
		},
			call: func(w *world, p obj, raw []byte) (*Result, error) { return w.rawOp(Review, raw) }, skip: map[string]bool{"attempt": true, "round": true}},
		{kind: KindDecision, target: func(p obj) string { return attemptDir(testFD, sdd1, p["attempt"].(string)) + "/decision.json" },
			extra: func(r *rand.Rand) map[string]any {
				return map[string]any{"bindings": Bindings{ContractRevision: rhex(r), ReviewSHA256: []string{}}}
			},
			call: func(w *world, p obj, raw []byte) (*Result, error) { return w.rawOp(Decide, raw) }, skip: map[string]bool{"attempt": true}},
		{kind: KindFinalization, target: func(p obj) string { return finalizationPath(testFD, sdd1) },
			call: func(w *world, p obj, raw []byte) (*Result, error) { return w.rawOp(Finalize, raw) }, skip: map[string]bool{}},
	}
	for _, pk := range kinds {
		pk := pk
		t.Run(string(pk.kind), func(t *testing.T) {
			w := newWorld(t)
			// the deny policy stays the fixed one; artifact and finding paths do not exist
			r := rand.New(rand.NewSource(int64(len(pk.kind)) * 7919))
			var allLeaves, mutated int
			covered := map[string]bool{}
			batch := 0
			batchSize := 3
			if pk.kind == KindAttempt {
				batchSize = 1 // every forged attempt costs a verification of its consumed files
			}
			for i := 0; i < perKind; i++ {
				if i%batchSize == 0 {
					for _, d := range []string{"attempts"} {
						_ = os.RemoveAll(filepath.Join(w.root, ".forgia", "fd", testFD, "sdd", sdd1, d))
					}
					_ = os.Remove(filepath.Join(w.root, filepath.FromSlash(finalizationPath(testFD, sdd1))))
					batch++
				}
				attempt := fmt.Sprintf("p%04d", i)
				p := genPayload(r, pk.kind, attempt)
				p = clone(p)
				canonical, err := contract.CanonicalOf(p)
				if err != nil {
					t.Fatal(err)
				}
				tr, _ := contract.ParseStrict(canonical)
				if is := w.sc.ValidatePayload(pk.kind, tr); len(is) != 0 {
					t.Fatalf("generated payload %d invalid: %+v\n%s", i, is, canonical)
				}
				var extra map[string]any
				if pk.extra != nil {
					extra = pk.extra(r)
				}
				rec, err := buildRecord(pk.kind, testFD, sdd1, canonical, w.now(), extra)
				if err != nil {
					t.Fatal(err)
				}
				rel := pk.target(p)
				writeFile(t, w.root, rel, string(rec))
				stored := vault.Revision(rec)
				before := w.files(true)

				// retries: reordered keys, added whitespace, \u escapes, all three
				variants := [][]byte{serialize(p, true, false, false), serialize(p, false, true, false), serialize(p, true, true, true)}
				for vi, raw := range variants {
					res, err := pk.call(w, p, raw)
					if err != nil {
						t.Fatalf("payload %d variant %d: %v", i, vi, err)
					}
					if res.Written || res.RecordSHA256 != stored || res.Record == nil {
						t.Fatalf("payload %d variant %d: %+v", i, vi, res)
					}
				}
				// a mutation of a leaf is a conflict and writes nothing
				var ls [][]string
				leaves(p, nil, &ls)
				var todo [][]string
				if i < 40 {
					todo = ls
				} else {
					todo = [][]string{ls[i%len(ls)]}
				}
				for _, lp := range todo {
					allLeaves++
					if pk.skip[lp[0]] && len(lp) == 1 {
						continue
					}
					m, ok := mutateLeaf(t, w.sc, pk.kind, p, lp)
					if !ok {
						continue
					}
					mutated++
					covered[strings.Join(stripIdx(lp), "/")] = true
					_, err := pk.call(w, m, serialize(m, false, false, false))
					if errCode(err) != vault.CodeConflict {
						t.Fatalf("payload %d leaf %v: want conflict, got %v", i, lp, err)
					}
				}
				after := w.files(true)
				sameFiles(t, after, before, fmt.Sprintf("payload %d", i))
				if t.Failed() {
					t.FailNow()
				}
			}
			t.Logf("%s: %d payloads, %d leaf mutations tried, %d conflicts, %d distinct leaf paths", pk.kind, perKind, allLeaves, mutated, len(covered))
			if mutated < perKind {
				t.Errorf("only %d mutations", mutated)
			}
		})
	}
}

func stripIdx(p []string) []string {
	out := make([]string, len(p))
	for i, s := range p {
		if _, err := strconv.Atoi(s); err == nil {
			s = "*"
		}
		out[i] = s
	}
	return out
}

// A retry returns the stored record after the artifact changed or moved, the
// deny policy changed or the contract changed.
func TestIdenticalRetryIgnoresChangedWorld(t *testing.T) {
	for _, finalized := range []bool{false, true} {
		w := newWorld(t)
		w.setup()
		writeFile(t, w.root, "out/log.txt", "evidence\n")
		sum := vault.Revision([]byte("evidence\n"))
		_, err := w.open("a-1", "")
		must(t, err)
		rp := w.reportPayload("a-1", "delivered")
		rp["artifacts"] = list(obj{"path": "out/log.txt", "sha256": sum, "description": "log"})
		rr, err := w.report(rp)
		must(t, err)
		rv := w.reviewPayload("a-1", 1, "accept", rr.RecordSHA256, rp)
		rv["findings"] = list(obj{"severity": "note", "text": "t", "path": "out/log.txt"})
		rvr, err := w.review(rv)
		must(t, err)
		dp := decisionFor("a-1", "accepted", "", 1, lead)
		dr, err := w.decide(dp)
		must(t, err)
		type call struct {
			fn  func(context.Context, *vault.Tx, Kit, PayloadRequest) (*Result, error)
			p   obj
			sha string
		}
		calls := map[string]call{"report": {Report, rp, rr.RecordSHA256}, "review": {Review, rv, rvr.RecordSHA256}, "decide": {Decide, dp, dr.RecordSHA256}}
		steps := []struct {
			name  string
			world func()
		}{
			{"artifact changed", func() { writeFile(t, w.root, "out/log.txt", "changed\n") }},
			{"artifact moved", func() {
				must(t, os.Rename(filepath.Join(w.root, "out", "log.txt"), filepath.Join(w.root, "out", "moved.txt")))
			}},
			{"deny policy changed", func() { setReadDeny(t, w.root, "out/**", "secrets/**") }},
		}
		if finalized {
			fp := finalizationFor("a-1", dr.RecordSHA256, w.contractRev(sdd1))
			fr, err := w.finalize(fp)
			must(t, err)
			calls["finalize"] = call{Finalize, fp, fr.RecordSHA256}
		} else {
			steps = append(steps, struct {
				name  string
				world func()
			}{"contract changed", func() { w.updateSDD(sdd1, func(d obj) { d["goal"] = "Changed goal." }) }},
				struct {
					name  string
					world func()
				}{"pin changed", func() { writeFile(t, w.root, guidelineRel, "rule: changed\n") }},
				struct {
					name  string
					world func()
				}{"parent FD abandoned", func() { w.must(w.transition("", contract.StatusAbandoned, "stop", nil, lead)) }})
		}
		for _, st := range steps {
			st.world()
			for name, c := range calls {
				res, err := w.rawOp(c.fn, mustMarshal(t, c.p))
				if err != nil || res.Written || res.RecordSHA256 != c.sha {
					t.Errorf("finalized=%v %s after %s: %v %+v", finalized, name, st.name, err, res)
				}
			}
		}
	}
}
