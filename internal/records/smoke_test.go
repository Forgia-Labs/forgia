package records

import (
	"context"
	"testing"
)

func TestSmokeFullFlow(t *testing.T) {
	w := newWorld(t)
	w.setup()
	f := w.acceptFlow("a-1", "")
	if !f.open.Written || f.open.Sequence != 1 || f.open.BundleSHA256 == "" {
		t.Fatalf("open: %+v", f.open)
	}
	cur := w.contractRev(sdd1)
	fin, err := w.finalize(finalizationFor("a-1", f.decision.RecordSHA256, cur))
	if err != nil {
		t.Fatal(err)
	}
	if !fin.Written {
		t.Fatal("not written")
	}
	issues, err := Verify(context.Background(), w.s, w.k, testFD, sdd1)
	if err != nil || len(issues) != 0 {
		t.Fatalf("verify: %v %+v", err, issues)
	}
	t.Log(string(readFile(t, w.root, worklogPath(testFD, sdd1))))
}
