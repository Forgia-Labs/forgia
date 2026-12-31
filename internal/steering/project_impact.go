package steering

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

const maxImpactSDDs = 1000

type ImpactGuide struct {
	Document       string   `json:"document"`
	PreviousPath   string   `json:"previous_path,omitempty"`
	PreviousSHA256 string   `json:"previous_sha256,omitempty"`
	PreviousPhases []string `json:"previous_phases,omitempty"`
	Path           string   `json:"path,omitempty"`
	SHA256         string   `json:"sha256,omitempty"`
	Phases         []string `json:"phases,omitempty"`
	Change         string   `json:"change"`
}

type PackageImpact struct {
	FD                string        `json:"fd"`
	SDD               string        `json:"sdd"`
	Action            string        `json:"action"`
	Reason            string        `json:"reason,omitempty"`
	Attempt           string        `json:"attempt,omitempty"`
	EligibleAttempt   bool          `json:"eligible_attempt"`
	ArtifactsVerified bool          `json:"artifacts_verified"`
	Guides            []ImpactGuide `json:"guides"`
}

type selectionView struct {
	View
	resolved contract.SteeringResolved
}

func (v selectionView) Resolved(context.Context, *vault.Store) (contract.SteeringResolved, error) {
	return v.resolved, nil
}

// ProjectPackageImpact reports current drift for the guides of one package.
// It reads paired contracts and existing evidence without changing either.
func ProjectPackageImpact(ctx context.Context, s *vault.Store, env contract.Env, id string) ([]PackageImpact, error) {
	if !ValidID(id) {
		return nil, vault.Errorf(vault.CodeInvalidInput, "a valid package ID is required")
	}
	if _, err := activeSnapshot(ctx, s, ""); err != nil {
		return nil, err
	}
	list, err := Resolve(ctx, s, "")
	if err != nil {
		return nil, err
	}
	return projectPackageImpact(ctx, s, env, list, id)
}

func projectPackageImpact(ctx context.Context, s *vault.Store, env contract.Env, list contract.SteeringResolved, id string) ([]PackageImpact, error) {
	fds, err := contract.ListFDs(ctx, s, env)
	if err != nil {
		return nil, err
	}
	view := selectionView{resolved: list}
	var scanned int
	out := make([]PackageImpact, 0)
	for _, fd := range fds {
		sdds, err := contract.ListSDDs(ctx, s, env, fd.Ref.FD)
		if err != nil {
			return nil, err
		}
		scanned += len(sdds)
		if scanned > maxImpactSDDs {
			return nil, fail("steering_impact_limit", ProjectManifestPath, "more than %d active paired SDDs require an impact scan", maxImpactSDDs)
		}
		for _, item := range sdds {
			impact, affected, err := impactForSDD(ctx, s, env, view, item, id)
			if err != nil {
				return nil, err
			}
			if affected {
				out = append(out, impact)
			}
		}
	}
	return out, nil
}

func impactForSDD(ctx context.Context, s *vault.Store, env contract.Env, view selectionView, item contract.Item, id string) (PackageImpact, bool, error) {
	impact := PackageImpact{FD: item.Ref.FD, SDD: item.Ref.SDD, Guides: []ImpactGuide{}}
	if !item.Valid {
		return impact, false, fail("steering_impact_invalid_sdd", item.Path, "repair the paired SDD before projecting its steering impact")
	}
	doc, err := s.ReadFile(ctx, item.Path, contract.MaxContractBytes)
	if err != nil {
		return impact, false, err
	}
	if doc.Revision != item.ContractRevision {
		return impact, false, conflict("steering_impact_changed", "an SDD changed while its steering impact was read")
	}
	var spec contract.SDD
	if err := json.Unmarshal(doc.Data, &spec); err != nil {
		return impact, false, fail("steering_impact_invalid_sdd", item.Path, "the validated SDD could not be decoded")
	}
	prefix := contract.SteeringPrefix + id + "/"
	relevant := false
	for _, g := range spec.Guidelines {
		if strings.HasPrefix(g.Path, prefix) {
			relevant = true
			break
		}
	}
	if !relevant {
		return impact, false, nil
	}
	terminal := item.Status.Value == "finalized" || item.Status.Value == "cancelled"
	drift := contract.SteeringDrift(ctx, s, view, spec.Guidelines)
	if drift.Unknown {
		impact.Action, impact.Reason = contract.SteeringUnknown, drift.Reason
		if terminal {
			impact.Action = contract.SteeringHistorical
		}
		return impact, true, nil
	}
	phases := make(map[string][]string)
	for _, doc := range view.resolved.Documents {
		if doc.Package == id {
			phases[doc.Path] = doc.Phases
		}
	}
	for _, g := range drift.Records {
		if g.Package != id || g.State == contract.SteeringSame {
			continue
		}
		old, found, err := view.Installed(ctx, s, g.Path)
		if err != nil {
			return impact, false, err
		}
		if !found || old.SHA256 != g.SHA256 {
			impact.Action, impact.Reason = contract.SteeringUnknown, "the previous guide bytes could not be verified"
			if terminal {
				impact.Action = contract.SteeringHistorical
			}
			return impact, true, nil
		}
		impact.Guides = append(impact.Guides, ImpactGuide{
			Document: g.Document, PreviousPath: g.Path, PreviousSHA256: g.SHA256, PreviousPhases: old.Phases,
			Path: g.Selected.Path, SHA256: g.Selected.SHA256, Phases: phases[g.Selected.Path], Change: g.State,
		})
	}
	for _, g := range drift.Missing {
		if g.Package != id {
			continue
		}
		impact.Guides = append(impact.Guides, ImpactGuide{
			Document: g.Document, Path: g.Path, SHA256: g.SHA256, Phases: phases[g.Path], Change: "added",
		})
	}
	if len(impact.Guides) == 0 {
		return impact, false, nil
	}
	if terminal {
		impact.Action = contract.SteeringHistorical
		return impact, true, nil
	}
	var evidence contract.SteeringEvidence
	if env.Derived != nil {
		evidence, err = env.Derived.SteeringEvidence(item.Ref.FD, item.Ref.SDD, item.ContractRevision)
		if err != nil {
			return impact, false, err
		}
	}
	impact.Attempt = evidence.Attempt
	impact.EligibleAttempt = evidence.Eligible
	impact.ArtifactsVerified = evidence.ArtifactsVerified
	if drift.NeedsRebind() {
		impact.Action = contract.SteeringRebindRequired
		return impact, true, nil
	}
	impact.Action = "review-required"
	impact.Reason = "no eligible delivered attempt with verified local artifacts"
	if evidence.Invalid {
		impact.Action, impact.Reason = contract.SteeringUnknown, "the existing attempt evidence could not be validated"
	} else if evidence.Eligible && evidence.ArtifactsVerified {
		verified, err := contract.VerifySteeringGuides(ctx, s, drift.Changed())
		if err != nil {
			return impact, false, err
		}
		impact.Action = contract.SteeringVerification(drift, evidence, contract.SteeringFlags{GuidesVerified: verified}).Status
		impact.Reason = ""
		if impact.Action == contract.SteeringUnknown {
			impact.Reason = "the selected guide bytes could not be verified"
		}
	}
	return impact, true, nil
}
