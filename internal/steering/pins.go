package steering

import (
	"context"
	"slices"
	"sort"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Pin is one active package: an exact version, the digest of its manifest,
// the digest of the archive it was installed from, and the selected scopes.
type Pin struct {
	ID, Version, PackageDigest, ArchiveSHA256 string
	Scopes                                    []string // sorted; never nil
}

// PinRequest asks Activate or Upgrade to pin ID at Version.
type PinRequest struct {
	ID, Version string
	// Scopes selects scopes by name; AllScopes selects every scope the version
	// declares. They exclude each other.
	Scopes    []string
	AllScopes bool
	// ExpectedRevision, when set, must be the current revision of pins.json
	// ("" binds the change to the revision read under the lock).
	ExpectedRevision string
}

// PinResult is the pin after the change.
type PinResult struct {
	Pin          Pin
	PinsRevision string
	Changed      bool
	FromVersion  string // upgrade only
}

// pinSet describes one selection. Its revision identifies the authoritative file.
type pinSet struct {
	pins     []Pin
	revision string
	managed  bool
}

func (ps pinSet) find(id string) int {
	return slices.IndexFunc(ps.pins, func(p Pin) bool { return p.ID == id })
}

func encodePins(pins []Pin) ([]byte, error) {
	list := make([]map[string]any, 0, len(pins))
	for _, p := range pins {
		list = append(list, map[string]any{"id": p.ID, "version": p.Version, "package_digest": p.PackageDigest,
			"archive_sha256": p.ArchiveSHA256, "scopes": p.Scopes})
	}
	return canonicalLine(map[string]any{"schema": SchemaPins, "packages": list})
}

// parsePins accepts only the exact stored form: canonical, sorted by package
// identifier without repetition, scopes sorted without repetition.
func parsePins(raw []byte) ([]Pin, bool) {
	tree, ok := parseCanonical(raw, "schema", "packages")
	if !ok || strOf(tree, "schema") != SchemaPins {
		return nil, false
	}
	list := tree.Get("packages")
	if list.Kind != contract.KindArray || len(list.Items) > MaxPins {
		return nil, false
	}
	pins := make([]Pin, 0, len(list.Items))
	for _, v := range list.Items {
		if v.Kind != contract.KindObject || len(v.Members) != 5 {
			return nil, false
		}
		p := Pin{ID: strOf(v, "id"), Version: strOf(v, "version"), PackageDigest: strOf(v, "package_digest"),
			ArchiveSHA256: strOf(v, "archive_sha256"), Scopes: []string{}}
		sc := v.Get("scopes")
		if sc == nil || sc.Kind != contract.KindArray || len(sc.Items) > maxScopes {
			return nil, false
		}
		for _, it := range sc.Items {
			if it.Kind != contract.KindString || !ValidID(it.Str) || (len(p.Scopes) > 0 && p.Scopes[len(p.Scopes)-1] >= it.Str) {
				return nil, false
			}
			p.Scopes = append(p.Scopes, it.Str)
		}
		if !ValidID(p.ID) || !ValidVersion(p.Version) || !sha256RE.MatchString(p.PackageDigest) ||
			!sha256RE.MatchString(p.ArchiveSHA256) || (len(pins) > 0 && pins[len(pins)-1].ID >= p.ID) {
			return nil, false
		}
		pins = append(pins, p)
	}
	return pins, true
}

// readPins projects the active selection from the managed TOML or the legacy JSON.
func readPins(ctx context.Context, s *vault.Store) (pinSet, error) {
	project, err := ReadProjectSelection(ctx, s)
	if err != nil {
		return pinSet{}, err
	}
	if project.Revision != "" {
		return pinSet{pins: project.Manifest.activePins(), revision: project.Revision, managed: true}, nil
	}
	doc, err := s.ReadFile(ctx, PinsPath, MaxManifestBytes)
	if selectionFileAbsent(err) {
		return pinSet{}, nil
	}
	if err != nil {
		if unusable(err) {
			return pinSet{}, fail("steering_pins_invalid", PinsPath, "the pins file cannot be read as a regular file")
		}
		return pinSet{}, err
	}
	pins, ok := parsePins(doc.Data)
	if !ok {
		return pinSet{}, fail("steering_pins_invalid", PinsPath, "the pins file is not a valid canonical pins file")
	}
	return pinSet{pins: pins, revision: doc.Revision}, nil
}

// Activate pins a package that is not active yet. The same request for a pin
// that already exists changes nothing.
func Activate(ctx context.Context, s *vault.Store, req PinRequest) (PinResult, error) {
	return changePin(ctx, s, req, false)
}

// Upgrade moves the pin of an active package to a higher installed version.
// Without scope flags the selected scopes are kept. The files of the earlier
// version are not touched.
func Upgrade(ctx context.Context, s *vault.Store, req PinRequest) (PinResult, error) {
	return changePin(ctx, s, req, true)
}

// changePin verifies the target version in full and then writes pins.json
// once: created when absent, else replaced only at the revision that was read.
// Nothing but pins.json is written.
func changePin(ctx context.Context, s *vault.Store, req PinRequest, upgrade bool) (PinResult, error) {
	var out PinResult
	if !ValidID(req.ID) || !ValidVersion(req.Version) {
		return out, vault.Errorf(vault.CodeInvalidInput, "a package identifier and a MAJOR.MINOR.PATCH version are required")
	}
	if req.AllScopes && len(req.Scopes) > 0 {
		return out, vault.Errorf(vault.CodeInvalidInput, "name scopes or select all scopes, not both")
	}
	err := s.WithLock(ctx, func(tx *vault.Tx) error {
		set, err := readPins(ctx, tx.Store)
		if err != nil {
			return err
		}
		if set.managed {
			return fail("steering_project_managed", ProjectManifestPath, "use the managed package workflow for this vault")
		}
		if req.ExpectedRevision != "" && req.ExpectedRevision != set.revision {
			return conflict("steering_pins_changed", "the pins file is not at the expected revision")
		}
		idx := set.find(req.ID)
		var cur Pin
		if idx >= 0 {
			cur = set.pins[idx]
		}
		if upgrade {
			if idx < 0 {
				return fail("steering_not_active", PinsPath, "%s is not active", req.ID)
			}
			if compareVersions(req.Version, cur.Version) <= 0 {
				return fail("steering_not_higher", PinsPath, "%s is not higher than the active version %s", req.Version, cur.Version)
			}
		}
		in, err := loadVersion(ctx, tx.Store, req.ID, req.Version)
		if err != nil {
			return err
		}
		if in == nil {
			return fail("steering_not_installed", receiptPath(req.ID, req.Version), "%s@%s is not installed", req.ID, req.Version)
		}
		issues, err := verifyTree(ctx, tx.Store, in)
		if err != nil {
			return err
		}
		if len(issues) > 0 {
			return failAll(issues)
		}

		declared := in.man.scopeIDs()
		scopes := []string{}
		switch {
		case req.AllScopes:
			for id := range declared {
				scopes = append(scopes, id)
			}
		case len(req.Scopes) > 0:
			scopes = append(scopes, req.Scopes...)
		case upgrade:
			scopes = append(scopes, cur.Scopes...)
		}
		sort.Strings(scopes)
		scopes = slices.Compact(scopes)
		for _, sc := range scopes {
			if !declared[sc] {
				return fail("steering_scope_unknown", manifestPath(req.ID, req.Version), "%s@%s does not declare the scope %q", req.ID, req.Version, sc)
			}
		}
		pin := Pin{ID: req.ID, Version: req.Version, PackageDigest: in.rec.PackageDigest, ArchiveSHA256: in.rec.ArchiveSHA256, Scopes: scopes}
		out = PinResult{Pin: pin, PinsRevision: set.revision}

		next := slices.Clone(set.pins)
		switch {
		case upgrade:
			out.FromVersion = cur.Version
			next[idx] = pin
		case idx >= 0:
			if cur.Version == pin.Version && cur.PackageDigest == pin.PackageDigest &&
				cur.ArchiveSHA256 == pin.ArchiveSHA256 && slices.Equal(cur.Scopes, pin.Scopes) {
				return nil // the identical pin: nothing to write
			}
			is := issue("steering_already_active", PinsPath, "%s is active at version %s", req.ID, cur.Version)
			is.Repair = "forgia steering upgrade"
			return failAll([]contract.Issue{is})
		case len(next) >= MaxPins:
			return fail("steering_too_many", PinsPath, "at most %d packages can be active", MaxPins)
		default:
			next = append(next, pin)
			sort.Slice(next, func(i, j int) bool { return next[i].ID < next[j].ID })
		}
		data, err := encodePins(next)
		if err != nil {
			return err
		}
		var doc vault.Document
		if set.revision == "" {
			doc, err = tx.Create(ctx, PinsPath, data)
		} else {
			doc, err = tx.Replace(ctx, PinsPath, set.revision, data)
		}
		if err != nil {
			return err
		}
		out.PinsRevision, out.Changed = doc.Revision, true
		return nil
	})
	if err != nil {
		return PinResult{}, err
	}
	return out, nil
}
