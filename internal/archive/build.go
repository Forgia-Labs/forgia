package archive

import (
	"context"
	"io"

	"github.com/forgia-labs/forgia/internal/vault"
)

type fileSource struct {
	*io.SectionReader
	h *vault.ReadHandle
}

func (f fileSource) Close() error { return f.h.Close() }

// buildFailure maps a pack streaming error: a source that differs from the
// plan or is missing is source_changed; any other error, including a missing
// tmp/<txn> parent, stays an I/O error.
func buildFailure(err error, srcMissing bool) error {
	if rule, ok := RuleOf(err); ok && rule == ruleMemberMismatch || srcMissing && vault.IsNotFound(err) {
		return errSourceChanged("a source file")
	}
	return err
}

// build streams every pack into tmp/<txn>/ without the vault lock (step 3):
// the sources are read through openFile and checked against the plan while
// they stream (source_changed). Then the journal moves to built with each
// pack's SHA-256 and size.
func (r *txnRun) build(ctx context.Context, plan *txnPlan) error {
	sums := make([]vault.StreamResult, len(plan.packs))
	for i, pp := range plan.packs {
		pp := pp
		srcMissing := false
		ms := make([]PackWriteMember, 0, len(pp.refs))
		for _, ref := range pp.refs {
			rel := pp.rels[ref.Member]
			ms = append(ms, PackWriteMember{Member: ref.Member, LogicalPath: ref.LogicalPath, SHA256: ref.SHA256, Size: ref.Size,
				Open: func() (io.ReadCloser, error) {
					h, err := openFile(ctx, r.s, r.k, "build.open", rel, r.lim.MaxMemberBytes)
					if err != nil {
						if vault.IsNotFound(err) {
							srcMissing = true
						}
						return nil, err
					}
					return fileSource{io.NewSectionReader(h, 0, h.Size()), h}, nil
				}})
		}
		rel := tmpDir + "/" + r.j.Txn + "/" + pp.jp.Name + ".zip"
		res, err := r.s.CreateStreamUnlocked(ctx, rel, MaxPackBytes, "", func(w io.Writer) error {
			_, err := WritePack(w, ms, r.now, r.lim)
			return err
		})
		if err != nil {
			return buildFailure(err, srcMissing)
		}
		sums[i] = res
		if err := r.hook("build.after_pack"); err != nil {
			return err
		}
	}
	err := r.transition(ctx, "build.journal", "built", func(j *Journal) {
		for i := range j.Packs {
			j.Packs[i].PackSHA256, j.Packs[i].Size = sums[i].SHA256, sums[i].Size
		}
	})
	if err != nil {
		return err
	}
	return r.hook("built.after_journal")
}
