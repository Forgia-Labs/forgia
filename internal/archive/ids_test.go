package archive

import "testing"

func TestParseIdentity(t *testing.T) {
	rev := hex64('a')
	good := []struct{ in, base, str string }{
		{"fd:FD-3fa2", "fd:FD-3fa2", "fd:FD-3fa2"},
		{"fd:FD-3fa2@" + rev, "fd:FD-3fa2", "fd:FD-3fa2@" + rev},
		{"sdd:FD-3fa2/SDD-001", "sdd:FD-3fa2/SDD-001", "sdd:FD-3fa2/SDD-001"},
		{"sdd:FD-3fa2/SDD-001@" + rev, "sdd:FD-3fa2/SDD-001", "sdd:FD-3fa2/SDD-001@" + rev},
		{"legacy-fd:FD-0007", "legacy-fd:FD-0007", "legacy-fd:FD-0007"},
		{"legacy-fd:FD-0007@" + rev, "legacy-fd:FD-0007", "legacy-fd:FD-0007@" + rev},
		{"fd:FD-1", "fd:FD-1", "fd:FD-1"},
		{"sdd:FD-AbC123/SDD-9", "sdd:FD-AbC123/SDD-9", "sdd:FD-AbC123/SDD-9"},
		{"fd:FD-0123456789", "fd:FD-0123456789", "fd:FD-0123456789"},
	}
	for _, c := range good {
		id, err := ParseIdentity(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if id.Base() != c.base || id.String() != c.str {
			t.Errorf("%q: base %q string %q", c.in, id.Base(), id.String())
		}
		again, err := ParseIdentity(id.String())
		if err != nil || again != id {
			t.Errorf("%q: round trip %+v %v", c.in, again, err)
		}
	}
	bad := []string{
		"", "fd", "FD-1", "fd:", "fd:FD", "fd:SDD-1", "fd:FD-1/SDD-1", "fd:fd-1", "fd:FD-01234567890",
		"sdd:FD-1", "sdd:FD-1/", "sdd:/SDD-1", "sdd:FD-1/FD-2", "sdd:SDD-1/SDD-1", "sdd:FD-1/SDD-1/x",
		"epic:FD-1", "legacy:FD-1", "fd:FD-1@", "fd:FD-1@" + rev + "@" + rev, "fd:FD-1@" + rev[:63],
		"fd:FD-1@" + hex64('A'), "fd:FD-1@" + rev + "0", "fd:FD-1@x", "fd:FD-é", "fd:FD-1 ", " fd:FD-1",
		"sdd:FD-1/SDD-1@@" + rev, "legacy-fd:FD-1/SDD-1", "FD:FD-1", "fd:FD-1\x00", "sdd:FD-1\\SDD-1",
	}
	for _, in := range bad {
		if _, err := ParseIdentity(in); err == nil {
			t.Errorf("%q accepted", in)
		} else if r, ok := RuleOf(err); ok {
			t.Errorf("%q: unexpected rule %s", in, r)
		}
	}
	if len(good)+len(bad) < 30 {
		t.Error("fewer than 30 cases")
	}
}

func TestValidTxnAndPackName(t *testing.T) {
	for _, s := range []string{"tx-20261205T101500Z-9f3a1c2e", "tx-20261205T101500Z-9f3a1c2e-1", "tx-20261205T101500Z-9f3a1c2e-999"} {
		if !ValidTxn(s) {
			t.Errorf("%s", s)
		}
	}
	for _, s := range []string{"", "tx-1", "tx-20261205T101500Z-9F3a1c2e", "tx-20261205T101500Z-9f3a1c2e-1000", "tx-20261205T101500Z-9f3a1c2e-", "x-20261205T101500Z-9f3a1c2e"} {
		if ValidTxn(s) {
			t.Errorf("%s accepted", s)
		}
	}
	if !ValidPackName(pk1) || ValidPackName("pack-2026-1") || ValidPackName(pk1+"x") || ValidPackName("Pack-20261205-9f3a1c2e") {
		t.Error("pack name")
	}
}
