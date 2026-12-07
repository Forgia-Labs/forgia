package records

import (
	"context"
	"io/fs"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// File names inside an attempt directory and the SDD directory.
const (
	fileAttempt      = "attempt.json"
	fileBundle       = "bundle.json"
	fileReport       = "executor-report.json"
	fileDecision     = "decision.json"
	fileFinalization = "finalization.json"
	fileWorklog      = "WORKLOG.md"
	dirContract      = "contract"
	dirAttempts      = "attempts"

	maxPathBytes = 1024
	maxURIBytes  = 2048
	// MaxArtifactBytes bounds a vault-relative artifact file that is hashed.
	MaxArtifactBytes = 32 << 20
)

func sddDir(fd, sdd string) string         { return contract.SDDFiles(fd, sdd).Dir }
func attemptsDir(fd, sdd string) string    { return path.Join(sddDir(fd, sdd), dirAttempts) }
func attemptDir(fd, sdd, id string) string { return path.Join(attemptsDir(fd, sdd), id) }
func worklogPath(fd, sdd string) string    { return path.Join(sddDir(fd, sdd), fileWorklog) }
func finalizationPath(fd, sdd string) string {
	return path.Join(sddDir(fd, sdd), fileFinalization)
}

// CleanRel is the path rule of records: the store's relative-path rule
// (non-empty, no NUL or backslash, fs.ValidPath, not ".") plus at most 1024
// bytes. It returns nil for an acceptable path.
func CleanRel(rel string) error {
	if rel == "" || strings.ContainsRune(rel, 0) || strings.Contains(rel, `\`) {
		return vault.Errorf(vault.CodeInvalidInput, "invalid path")
	}
	if !fs.ValidPath(rel) || rel == "." {
		return vault.Errorf(vault.CodeInvalidInput, "path must be project-relative without traversal")
	}
	if len(rel) > maxPathBytes {
		return vault.Errorf(vault.CodeInvalidInput, "path exceeds %d bytes", maxPathBytes)
	}
	return nil
}

// CheckURI applies the artifact URI rule: parses with net/url, scheme exactly
// https, non-empty host, no userinfo, at most 2048 bytes.
func CheckURI(raw string) error {
	if len(raw) > maxURIBytes {
		return vault.Errorf(vault.CodeInvalidInput, "uri exceeds %d bytes", maxURIBytes)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return vault.Errorf(vault.CodeInvalidInput, "uri cannot be parsed")
	}
	if u.Scheme != "https" {
		return vault.Errorf(vault.CodeInvalidInput, "uri scheme must be https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return vault.Errorf(vault.CodeInvalidInput, "uri has no host")
	}
	if u.User != nil {
		return vault.Errorf(vault.CodeInvalidInput, "uri must not carry user information")
	}
	return nil
}

// checkPayloadRefs applies, to a new record only, the path, URI and artifact
// digest rules of the payload (step 3 of every write). Paths: changes[].path,
// findings[].path, artifacts[].path pass CleanRel and the read deny policy of
// the store; artifact uri values must be https; an artifact path is hashed and
// must equal sha256.
func checkPayloadRefs(ctx context.Context, s *vault.Store, tree *contract.Value) error {
	var out []contract.Issue
	pathFields := []struct{ arr, key string }{{"changes", "path"}, {"findings", "path"}, {"artifacts", "path"}}
	for _, pf := range pathFields {
		a := tree.Get(pf.arr)
		if a == nil || a.Kind != contract.KindArray {
			continue
		}
		for i, it := range a.Items {
			pv := it.Get(pf.key)
			if pv == nil || pv.Kind != contract.KindString {
				continue
			}
			ptr := "/" + pf.arr + "/" + strconv.Itoa(i) + "/" + pf.key
			if err := CleanRel(pv.Str); err != nil {
				out = append(out, issue(RulePathInvalid, "", ptr, "the path is not an acceptable project-relative path", "use a project-relative slash path without traversal"))
				continue
			}
			if err := s.CheckRead(pv.Str); err != nil {
				if vault.CodeOf(err) == vault.CodePolicyDenied {
					return &IssueError{Code: vault.CodePolicyDenied, Details: []contract.Issue{issue("policy_denied", "", ptr,
						"the path is denied for read by the guardrails policy",
						"name the change in a deviations text instead of listing the path")}}
				}
				return err
			}
		}
	}
	if a := tree.Get("artifacts"); a != nil && a.Kind == contract.KindArray {
		for i, it := range a.Items {
			base := "/artifacts/" + strconv.Itoa(i)
			if u := it.Get("uri"); u != nil && u.Kind == contract.KindString {
				if err := CheckURI(u.Str); err != nil {
					out = append(out, issue(RuleURIScheme, "", base+"/uri", "the artifact uri must be an https URL without user information", "use an https URI or a vault-relative path"))
				}
			}
		}
	}
	if len(out) > 0 {
		sortIssues(out)
		return &IssueError{Code: vault.CodeInvalidInput, Details: out}
	}
	// artifact path digests last: they read files
	if a := tree.Get("artifacts"); a != nil && a.Kind == contract.KindArray {
		for i, it := range a.Items {
			pv, sv := it.Get("path"), it.Get("sha256")
			if pv == nil || sv == nil || pv.Kind != contract.KindString {
				continue
			}
			res, err := s.HashFile(ctx, pv.Str, MaxArtifactBytes)
			if err != nil {
				if vault.IsNotFound(err) || vault.CodeOf(err) == vault.CodeInvalidInput {
					return &IssueError{Code: vault.CodeInvalidInput, Details: []contract.Issue{issue(RuleArtifactDigest, "", "/artifacts/"+strconv.Itoa(i)+"/path",
						"the artifact file is missing or not a regular file within the size limit", "record an existing artifact file")}}
				}
				return err
			}
			if res.SHA256 != sv.Str {
				return &IssueError{Code: vault.CodeInvalidInput, Details: []contract.Issue{issue(RuleArtifactDigest, "", "/artifacts/"+strconv.Itoa(i)+"/sha256",
					"the artifact file does not hash to the stated sha256", "recompute the digest of the artifact file")}}
			}
		}
	}
	return nil
}
