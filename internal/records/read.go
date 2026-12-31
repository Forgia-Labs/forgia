package records

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

var tempRe = regexp.MustCompile(`^\.tmp-[0-9a-f]{16}$`)

// recFile is one record file as read: exact bytes, digest and, when the file
// satisfies its schema, the parsed tree.
type recFile struct {
	Name, Rel string
	Data      []byte
	SHA       string
	Tree      *contract.Value
	OK        bool
}

// attemptRec is one committed attempt (attempt.json exists) with everything
// read from its directory.
type attemptRec struct {
	ID, Dir     string
	Rec         *recFile
	Doc         *AttemptDoc
	Report      *recFile
	ReportDoc   *ReportDoc
	Reviews     []*recFile
	ReviewDocs  []*ReviewDoc
	Decision    *recFile
	DecisionDoc *DecisionDoc
	SDDCopy     []byte
	Temps       []string
	Issues      []contract.Issue

	// Steering rechecks (FD-015), by file sequence. They are kept apart from
	// the reviews and the decision: RecheckIssues never enter Issues, so an
	// invalid recheck does not make the attempt corrupt. RecheckDocs and
	// RecheckOK run parallel to Rechecks (nil and false for a record that
	// does not decode or fails a load rule). BundleCopy is the consumed
	// bundle.json, read by the deep load only.
	Rechecks      []*recFile
	RecheckDocs   []*RecheckDoc
	RecheckOK     []bool
	RecheckIssues []contract.Issue
	BundleCopy    []byte
}

// incompleteDir is an attempt directory without attempt.json.
type incompleteDir struct {
	ID, Dir         string
	Entries         []vault.DirEntry
	ContractEntries []vault.DirEntry
	HasContract     bool
}

// sddState is everything the records of one SDD say.
type sddState struct {
	FD, SDD    string
	Attempts   []*attemptRec // committed, by sequence; unreadable ones last by id
	Incomplete []*incompleteDir
	Final      *recFile
	FinalDoc   *FinalizationDoc
	Temps      []string // project-relative paths of .tmp-* leftovers
	Issues     []contract.Issue
	// RecheckIssues are the findings on steering recheck records. They are
	// reported by Verify and the views and are not part of corrupt().
	RecheckIssues []contract.Issue
	deep          bool
}

// corrupt reports an error-severity issue anywhere in the SDD's records.
func (st *sddState) corrupt() bool { return contract.HasErrors(st.Issues) }

func (st *sddState) find(id string) *attemptRec {
	for _, a := range st.Attempts {
		if a.ID == id {
			return a
		}
	}
	return nil
}

func (st *sddState) findIncomplete(id string) *incompleteDir {
	for _, d := range st.Incomplete {
		if d.ID == id {
			return d
		}
	}
	return nil
}

// latest returns the committed attempt with the highest sequence, or nil.
func (st *sddState) latest() *attemptRec {
	var best *attemptRec
	for _, a := range st.Attempts {
		if a.Doc == nil {
			continue
		}
		if best == nil || a.Doc.Sequence > best.Doc.Sequence {
			best = a
		}
	}
	return best
}

func (st *sddState) committedCount() int { return len(st.Attempts) }

func (st *sddState) maxSequence() int {
	m := 0
	for _, a := range st.Attempts {
		if a.Doc != nil && a.Doc.Sequence > m {
			m = a.Doc.Sequence
		}
	}
	return m
}

func (a *attemptRec) state() string {
	switch {
	case a.Doc == nil:
		return "invalid"
	case a.Decision != nil:
		if a.DecisionDoc == nil {
			return "invalid"
		}
		return a.DecisionDoc.Payload.Decision
	case a.Report != nil:
		return "reported"
	}
	return "open"
}

func (a *attemptRec) verified() bool { return !contract.HasErrors(a.Issues) }

func (a *attemptRec) add(i contract.Issue) { a.Issues = append(a.Issues, i) }

func tooLarge(err error) bool {
	var ve *vault.Error
	return errors.As(err, &ve) && ve.Code == vault.CodeInvalidInput && ve.Err == nil
}

// readRec reads and validates one record file. A missing file is (nil, nil,
// nil). Parse, schema and size problems are issues (rule record_schema,
// document_too_large); I/O and policy failures are errors.
func readRec(ctx context.Context, s *vault.Store, sc *Schemas, k Kind, rel string) (*recFile, []contract.Issue, error) {
	doc, err := s.ReadFile(ctx, rel, MaxRecordBytes)
	switch {
	case err == nil:
	case vault.IsNotFound(err):
		return nil, nil, nil
	case tooLarge(err):
		return &recFile{Name: path.Base(rel), Rel: rel}, []contract.Issue{issue(RuleDocumentTooLarge, rel, "",
			"the record exceeds the 1 MiB limit", "restore the record from a backup")}, nil
	default:
		return nil, nil, err
	}
	rf := &recFile{Name: path.Base(rel), Rel: rel, Data: doc.Data, SHA: doc.Revision}
	var out []contract.Issue
	for _, i := range sc.ValidateRecord(k, doc.Data) {
		msg := i.Message
		if i.Rule != "schema" {
			msg = i.Rule + ": " + msg
		}
		out = append(out, issue(RuleRecordSchema, rel, i.Pointer, msg, "restore the record from a backup; records are never edited"))
	}
	if len(out) == 0 {
		tree, err := contract.ParseStrict(doc.Data)
		if err != nil {
			return nil, nil, vault.Errorf(vault.CodeIO, "a record parsed by the validator but not by the loader")
		}
		rf.Tree, rf.OK = tree, true
	}
	return rf, out, nil
}

func decode(rf *recFile, v any) bool {
	return rf != nil && rf.OK && json.Unmarshal(rf.Data, v) == nil
}

// loadSDD reads every record of one SDD, verifies the stored records and
// returns the state with all findings as issues. It never writes. Parse,
// schema and binding problems are issues; I/O and policy failures are errors.
func loadSDD(ctx context.Context, s *vault.Store, sc *Schemas, fd, sdd string) (*sddState, error) {
	return loadSDDMode(ctx, s, sc, fd, sdd, true)
}

// loadSDDMode is loadSDD with an option: deep reads and hashes the consumed
// files (the four contract copies and bundle.json) to verify them; the shallow
// form used by the read side of Derived checks everything that needs only the
// record files (parse, schema, bindings), so status listings stay cheap. Every
// mutating guard, Verify, Show and List are deep.
func loadSDDMode(ctx context.Context, s *vault.Store, sc *Schemas, fd, sdd string, deep bool) (*sddState, error) {
	if err := validateSDDRef(fd, sdd); err != nil {
		return nil, err
	}
	st := &sddState{FD: fd, SDD: sdd, deep: deep}
	adir := attemptsDir(fd, sdd)
	ents, err := s.ReadDir(ctx, adir)
	switch {
	case err == nil:
	case vault.IsNotFound(err):
		ents = nil
	case vault.CodeOf(err) == vault.CodeConflict:
		st.Issues = append(st.Issues, issue(RuleAttemptCorrupt, adir, "", "attempts is not a directory", "restore the directory structure"))
	default:
		return nil, err
	}
	for _, e := range ents {
		if e.Kind == vault.KindDir && attemptIDRe.MatchString(e.Name) {
			if err := st.loadAttemptDir(ctx, s, sc, e.Name); err != nil {
				return nil, err
			}
			continue
		}
		st.Issues = append(st.Issues, warning(RuleUnexpectedEntry, adir+"/"+e.Name, "entry is not an attempt directory", "remove the entry or move it out of attempts"))
	}
	sort.SliceStable(st.Attempts, func(i, j int) bool {
		a, b := st.Attempts[i], st.Attempts[j]
		if (a.Doc == nil) != (b.Doc == nil) {
			return a.Doc != nil
		}
		if a.Doc != nil && a.Doc.Sequence != b.Doc.Sequence {
			return a.Doc.Sequence < b.Doc.Sequence
		}
		return a.ID < b.ID
	})
	st.crossCheckSequences()
	if err := st.loadFinalization(ctx, s, sc); err != nil {
		return nil, err
	}
	if err := st.loadSDDTemps(ctx, s); err != nil {
		return nil, err
	}
	for _, a := range st.Attempts {
		st.Issues = append(st.Issues, a.Issues...)
		st.RecheckIssues = append(st.RecheckIssues, a.RecheckIssues...)
	}
	return st, nil
}

func (st *sddState) crossCheckSequences() {
	seen := map[int]string{}
	for _, a := range st.Attempts {
		if a.Doc == nil {
			continue
		}
		if prev, dup := seen[a.Doc.Sequence]; dup {
			a.add(issue(RuleRecordBinding, a.Dir+"/"+fileAttempt, "/sequence",
				fmt.Sprintf("the sequence is also used by attempt %s", prev), "records are never edited; restore from a backup"))
			continue
		}
		seen[a.Doc.Sequence] = a.ID
	}
}

func (st *sddState) loadSDDTemps(ctx context.Context, s *vault.Store) error {
	dir := sddDir(st.FD, st.SDD)
	ents, err := s.ReadDir(ctx, dir)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil
		}
		return err
	}
	for _, e := range ents {
		if e.Kind == vault.KindFile && tempRe.MatchString(e.Name) {
			rel := dir + "/" + e.Name
			st.Temps = append(st.Temps, rel)
			st.Issues = append(st.Issues, warning(RuleTempLeftover, rel, "a temporary file of an interrupted write is left behind", "forgia attempt repair"))
		}
	}
	return nil
}

func (st *sddState) loadFinalization(ctx context.Context, s *vault.Store, sc *Schemas) error {
	rel := finalizationPath(st.FD, st.SDD)
	rf, is, err := readRec(ctx, s, sc, KindFinalization, rel)
	if err != nil {
		return err
	}
	st.Issues = append(st.Issues, is...)
	if rf == nil {
		return nil
	}
	st.Final = rf
	var doc FinalizationDoc
	if !decode(rf, &doc) {
		return nil
	}
	st.FinalDoc = &doc
	add := func(rule, ptr, msg string) {
		st.Issues = append(st.Issues, issue(rule, rel, ptr, msg, "records are never edited; restore from a backup"))
	}
	if doc.FD != st.FD || doc.SDD != st.SDD {
		add(RuleRecordBinding, "/fd", "the record names another FD or SDD than its folder")
	}
	a := st.find(doc.Payload.Attempt)
	switch {
	case a == nil:
		add(RuleRecordBinding, "/payload/attempt", "the finalization names an attempt that is not committed")
	case a.Decision == nil || a.DecisionDoc == nil || a.DecisionDoc.Payload.Decision != "accepted":
		add(RuleRecordBinding, "/payload/decision_sha256", "the finalized attempt has no accepted decision")
	case a.Decision.SHA != doc.Payload.DecisionSHA256:
		add(RuleRecordBinding, "/payload/decision_sha256", "the decision digest differs from the stored decision")
	case a.DecisionDoc.Bindings.ContractRevision != doc.Payload.ContractRevision:
		add(RuleRecordBinding, "/payload/contract_revision", "the contract revision differs from the decision binding")
	}
	return nil
}

func (st *sddState) loadAttemptDir(ctx context.Context, s *vault.Store, sc *Schemas, id string) error {
	dir := attemptDir(st.FD, st.SDD, id)
	ents, err := s.ReadDir(ctx, dir)
	if err != nil {
		return err
	}
	has := map[string]vault.DirEntry{}
	for _, e := range ents {
		has[e.Name] = e
	}
	if e, ok := has[fileAttempt]; !ok || e.Kind != vault.KindFile {
		inc := &incompleteDir{ID: id, Dir: dir, Entries: ents}
		if c, ok := has[dirContract]; ok && c.Kind == vault.KindDir {
			inc.HasContract = true
			ce, err := s.ReadDir(ctx, dir+"/"+dirContract)
			if err != nil {
				return err
			}
			inc.ContractEntries = ce
		}
		for _, e := range ents {
			if e.Kind == vault.KindFile && tempRe.MatchString(e.Name) {
				st.Temps = append(st.Temps, dir+"/"+e.Name)
			}
		}
		for _, e := range inc.ContractEntries {
			if e.Kind == vault.KindFile && tempRe.MatchString(e.Name) {
				st.Temps = append(st.Temps, dir+"/"+dirContract+"/"+e.Name)
			}
		}
		st.Incomplete = append(st.Incomplete, inc)
		return nil
	}
	a := &attemptRec{ID: id, Dir: dir}
	st.Attempts = append(st.Attempts, a)
	// attempt.json
	rf, is, err := readRec(ctx, s, sc, KindAttempt, dir+"/"+fileAttempt)
	if err != nil {
		return err
	}
	a.Rec = rf
	a.Issues = append(a.Issues, is...)
	var doc AttemptDoc
	if decode(rf, &doc) {
		a.Doc = &doc
		a.bindHead(doc.Head, fileAttempt, doc.Payload.Attempt, st)
	}
	// report, reviews, decision
	if _, ok := has[fileReport]; ok {
		rf, is, err := readRec(ctx, s, sc, KindReport, dir+"/"+fileReport)
		if err != nil {
			return err
		}
		a.Report, a.Issues = rf, append(a.Issues, is...)
		var d ReportDoc
		if decode(rf, &d) {
			a.ReportDoc = &d
			a.bindHead(d.Head, fileReport, d.Payload.Attempt, st)
		}
	}
	var rounds []int
	for name, e := range has {
		if e.Kind != vault.KindFile {
			continue
		}
		if n, ok := parseReviewFile(name); ok {
			rounds = append(rounds, n)
		}
	}
	sort.Ints(rounds)
	for i, n := range rounds {
		name := ReviewFile(n)
		rf, is, err := readRec(ctx, s, sc, KindReview, dir+"/"+name)
		if err != nil {
			return err
		}
		a.Reviews = append(a.Reviews, rf)
		a.Issues = append(a.Issues, is...)
		var d ReviewDoc
		if decode(rf, &d) {
			a.ReviewDocs = append(a.ReviewDocs, &d)
			a.bindHead(d.Head, name, d.Payload.Attempt, st)
			if d.Payload.Round != n {
				a.add(issue(RuleRecordBinding, rf.Rel, "/payload/round", "the round differs from the file name", "records are never edited; restore from a backup"))
			}
		} else {
			a.ReviewDocs = append(a.ReviewDocs, nil)
		}
		if n != i+1 {
			a.add(issue(RuleRecordBinding, dir+"/"+name, "", "review rounds are not contiguous from 1", "records are never edited; restore from a backup"))
		}
	}
	if _, ok := has[fileDecision]; ok {
		rf, is, err := readRec(ctx, s, sc, KindDecision, dir+"/"+fileDecision)
		if err != nil {
			return err
		}
		a.Decision, a.Issues = rf, append(a.Issues, is...)
		var d DecisionDoc
		if decode(rf, &d) {
			a.DecisionDoc = &d
			a.bindHead(d.Head, fileDecision, d.Payload.Attempt, st)
		}
	}
	// unexpected entries and temp leftovers
	for _, e := range ents {
		name := e.Name
		switch {
		case name == fileAttempt, name == fileReport, name == fileDecision, name == fileBundle, name == dirContract:
		case tempRe.MatchString(name) && e.Kind == vault.KindFile:
			a.addTemp(dir + "/" + name)
		default:
			if _, ok := parseReviewFile(name); ok && e.Kind == vault.KindFile {
				continue
			}
			if _, ok := parseRecheckFile(name); ok {
				// a recheck entry of any kind is judged by loadRechecks
				continue
			}
			a.add(warning(RuleUnexpectedEntry, dir+"/"+name, "entry is not part of an attempt directory", "remove the entry or move it out of the attempt"))
		}
	}
	var cents []vault.DirEntry
	if c, ok := has[dirContract]; ok && c.Kind == vault.KindDir {
		if cents, err = s.ReadDir(ctx, dir+"/"+dirContract); err != nil {
			return err
		}
	}
	known := map[string]bool{st.SDD + ".json": true, st.SDD + ".md": true, st.FD + ".json": true, st.FD + ".md": true}
	for _, e := range cents {
		switch {
		case known[e.Name] && e.Kind == vault.KindFile:
		case tempRe.MatchString(e.Name) && e.Kind == vault.KindFile:
			a.addTemp(dir + "/" + dirContract + "/" + e.Name)
		default:
			a.add(warning(RuleUnexpectedEntry, dir+"/"+dirContract+"/"+e.Name, "entry is not a consumed contract copy", "remove the entry or move it out of the attempt"))
		}
	}
	st.Temps = append(st.Temps, a.Temps...)
	if a.Doc != nil {
		if err := a.verifyConsumed(ctx, s, st); err != nil {
			return err
		}
		a.verifyChain()
	}
	// steering rechecks: their own files, lists and issues
	return a.loadRechecks(ctx, s, sc, st, has)
}

func (a *attemptRec) addTemp(rel string) {
	a.Temps = append(a.Temps, rel)
	a.add(warning(RuleTempLeftover, rel, "a temporary file of an interrupted write is left behind", "forgia attempt repair"))
}

// bindHead checks the envelope identity against the path.
func (a *attemptRec) bindHead(h Head, name, payloadAttempt string, st *sddState) {
	rel := a.Dir + "/" + name
	if h.FD != st.FD || h.SDD != st.SDD {
		a.add(issue(RuleRecordBinding, rel, "/fd", "the record names another FD or SDD than its folder", "records are never edited; restore from a backup"))
	}
	if payloadAttempt != a.ID {
		a.add(issue(RuleRecordBinding, rel, "/payload/attempt", "the record names another attempt than its folder", "records are never edited; restore from a backup"))
	}
}

// expectedCopies returns the consumed file names relative to the attempt
// directory, sorted.
func expectedCopies(fd, sdd string) []string {
	out := []string{fileBundle,
		dirContract + "/" + sdd + ".json", dirContract + "/" + sdd + ".md",
		dirContract + "/" + fd + ".json", dirContract + "/" + fd + ".md"}
	sort.Strings(out)
	return out
}

// verifyConsumed checks the four contract copies and bundle.json against the
// digests of attempt.json.
func (a *attemptRec) verifyConsumed(ctx context.Context, s *vault.Store, st *sddState) error {
	rel := a.Dir + "/" + fileAttempt
	bad := func(rule, ptr, msg string) {
		a.add(issue(rule, rel, ptr, msg, "records are never edited; restore from a backup"))
	}
	want := map[string]string{}
	for i, f := range a.Doc.Consumed.Files {
		if _, dup := want[f.Path]; dup {
			bad(RuleRecordBinding, fmt.Sprintf("/consumed/files/%d", i), "a consumed file is listed twice")
		}
		want[f.Path] = f.SHA256
	}
	exp := expectedCopies(st.FD, st.SDD)
	if len(a.Doc.Consumed.Files) != len(exp) {
		bad(RuleRecordBinding, "/consumed/files", "the consumed files are not the four contract copies and bundle.json")
	}
	if !sort.SliceIsSorted(a.Doc.Consumed.Files, func(i, j int) bool { return a.Doc.Consumed.Files[i].Path < a.Doc.Consumed.Files[j].Path }) {
		bad(RuleRecordBinding, "/consumed/files", "the consumed files are not sorted by path")
	}
	digests := map[string]string{}
	for _, name := range exp {
		sum, ok := want[name]
		if !ok {
			bad(RuleRecordBinding, "/consumed/files", "the consumed file "+name+" is not listed")
		}
		if !st.deep {
			continue
		}
		doc, err := s.ReadFile(ctx, a.Dir+"/"+name, 2<<20)
		switch {
		case err == nil:
		case vault.IsNotFound(err):
			a.add(issue(RuleAttemptCorrupt, a.Dir+"/"+name, "", "a consumed file is missing", "restore the attempt directory from a backup"))
			continue
		case tooLarge(err):
			a.add(issue(RuleAttemptCorrupt, a.Dir+"/"+name, "", "a consumed file exceeds its size limit", "restore the attempt directory from a backup"))
			continue
		default:
			return err
		}
		digests[name] = doc.Revision
		if name == dirContract+"/"+st.SDD+".json" {
			a.SDDCopy = doc.Data
		}
		if name == fileBundle {
			a.BundleCopy = doc.Data
		}
		if ok && doc.Revision != sum {
			a.add(issue(RuleAttemptCorrupt, a.Dir+"/"+name, "", "a consumed file differs from the digest recorded at open", "restore the attempt directory from a backup"))
		}
	}
	if b, ok := digests[fileBundle]; ok && b != a.Doc.Consumed.BundleSHA256 {
		a.add(issue(RuleAttemptCorrupt, a.Dir+"/"+fileBundle, "", "bundle.json differs from consumed.bundle_sha256", "restore the attempt directory from a backup"))
	}
	if d, ok := digests[dirContract+"/"+st.SDD+".json"]; ok && d != a.Doc.Consumed.ContractRevision {
		bad(RuleRecordBinding, "/consumed/contract_revision", "the SDD copy does not hash to the consumed contract revision")
	}
	if d, ok := digests[dirContract+"/"+st.FD+".json"]; ok && d != a.Doc.Consumed.FDContractRevision {
		bad(RuleRecordBinding, "/consumed/fd_contract_revision", "the FD copy does not hash to the consumed FD revision")
	}
	if a.Doc.Payload.ContractRevision != a.Doc.Consumed.ContractRevision {
		bad(RuleRecordBinding, "/payload/contract_revision", "the stated contract revision differs from the consumed one")
	}
	if a.Doc.Payload.BundleSHA256 != "" && a.Doc.Payload.BundleSHA256 != a.Doc.Consumed.BundleSHA256 {
		bad(RuleRecordBinding, "/payload/bundle_sha256", "the stated bundle digest differs from the consumed one")
	}
	return nil
}

// verifyChain checks the bindings between the records of one attempt.
func (a *attemptRec) verifyChain() {
	bad := func(rf *recFile, ptr, msg string) {
		a.add(issue(RuleRecordBinding, rf.Rel, ptr, msg, "records are never edited; restore from a backup"))
	}
	if a.ReportDoc != nil && a.ReportDoc.Payload.ContractRevision != a.Doc.Consumed.ContractRevision {
		bad(a.Report, "/payload/contract_revision", "the report contract revision differs from the consumed one")
	}
	if a.Report == nil && len(a.Reviews) > 0 {
		bad(a.Reviews[0], "", "a review exists without a report")
	}
	for i, d := range a.ReviewDocs {
		if d == nil || a.Report == nil {
			continue
		}
		rf := a.Reviews[i]
		if d.Payload.Reviewed.ReportSHA256 != a.Report.SHA {
			bad(rf, "/payload/reviewed/report_sha256", "the review does not bind the stored report")
		}
		if a.ReportDoc != nil && d.Payload.Reviewed.ContractRevision != a.ReportDoc.Payload.ContractRevision {
			bad(rf, "/payload/reviewed/contract_revision", "the review binds another contract revision than the report")
		}
	}
	if a.Decision == nil || a.DecisionDoc == nil {
		return
	}
	b := a.DecisionDoc.Bindings
	if b.ContractRevision != a.Doc.Consumed.ContractRevision {
		bad(a.Decision, "/bindings/contract_revision", "the decision binds another contract revision than the consumed one")
	}
	switch {
	case a.Report == nil && b.ReportSHA256 != "":
		bad(a.Decision, "/bindings/report_sha256", "the decision binds a report that does not exist")
	case a.Report != nil && b.ReportSHA256 != a.Report.SHA:
		bad(a.Decision, "/bindings/report_sha256", "the decision does not bind the stored report")
	}
	if len(b.ReviewSHA256) != len(a.Reviews) {
		bad(a.Decision, "/bindings/review_sha256", "the decision binds another number of reviews than are stored")
	} else {
		for i, rf := range a.Reviews {
			if rf.SHA != b.ReviewSHA256[i] {
				bad(a.Decision, fmt.Sprintf("/bindings/review_sha256/%d", i), "the decision does not bind the stored review")
			}
		}
	}
	if a.DecisionDoc.Payload.ReviewedRounds != len(a.Reviews) {
		bad(a.Decision, "/payload/reviewed_rounds", "the decision names another number of reviewed rounds than are stored")
	}
	if a.ReportDoc != nil {
		if b.CodeRevision == nil || *b.CodeRevision != a.ReportDoc.Payload.CodeRevision {
			bad(a.Decision, "/bindings/code_revision", "the decision does not bind the report code revision")
		}
	} else if b.CodeRevision != nil {
		bad(a.Decision, "/bindings/code_revision", "the decision binds a code revision without a report")
	}
}

// acceptanceIDs returns the acceptance ids of the consumed SDD copy.
func (a *attemptRec) acceptanceIDs() ([]string, error) {
	var d struct {
		Acceptance []struct {
			ID string `json:"id"`
		} `json:"acceptance"`
	}
	if a.SDDCopy == nil || json.Unmarshal(a.SDDCopy, &d) != nil {
		return nil, &contract.PreconditionError{Details: []contract.Issue{issue(RuleAttemptCorrupt, a.Dir, "",
			"the consumed SDD copy cannot be read", "forgia attempt show")}}
	}
	out := make([]string, len(d.Acceptance))
	for i, x := range d.Acceptance {
		out[i] = x.ID
	}
	return out, nil
}
