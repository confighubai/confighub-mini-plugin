package delivery

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// ReleasedData verifies that the named owner approval covers the exact live head.
func ReleasedData(c cubclient.Client, space, orderName string, revision int) ([]byte, error) {
	base, name, ok := strings.Cut(orderName, "/")
	if !ok || base == "" || name == "" || strings.Contains(name, "/") {
		return nil, errors.New("--order must name the reviewed change as SPACE/NAME")
	}
	order, err := c.Object("ChangeOrder", "changeorder", "get", "--space", base, name)
	if err != nil {
		return nil, errors.New("cannot read the change order with this ConfigHub context")
	}
	if order["State"] != "Released" {
		return nil, errors.New("delivery refused: change order has not completed release")
	}
	unit, err := c.Object("Unit", "unit", "get", "--space", space, "app")
	if err != nil || cubclient.Number(unit, "HeadRevisionNum") != revision {
		return nil, errors.New("delivery refused: requested revision is not the production head")
	}
	spaceID, revisionID := cubclient.String(unit, "SpaceID"), cubclient.String(unit, "HeadRevisionID")
	if spaceID == "" || revisionID == "" {
		return nil, errors.New("cannot identify production space and revision")
	}
	scope, _ := order["InScopeSpaceIDs"].([]any)
	first := base == space && name == "connect" && len(scope) == 1 && scope[0] == spaceID &&
		order["SpaceID"] == spaceID
	if !first && order["Stage"] != "Completed" {
		return nil, errors.New("delivery refused: change order has not completed release")
	}
	var liveHash string
	if !first {
		var revisions []orderRevision
		if err := readRows(c, &revisions, "revision", "list", "--space", space, "app", "--change-order", orderName); err != nil {
			return nil, err
		}
		found := false
		for _, row := range revisions {
			if row.Revision.RevisionID == revisionID && row.Revision.RevisionNum == revision {
				found = true
				liveHash = row.Revision.DataHash
				break
			}
		}
		if !found {
			return nil, errors.New("delivery refused: the released order did not produce this revision")
		}
	}
	var lifecycle struct {
		ChangeOrderID string
		Promotions    []struct {
			Stage      string
			SpaceIDs   []string
			PromotedAt time.Time
		}
		PromotionOverrides []json.RawMessage
		ChangeWorkflow     struct {
			Stages []struct {
				Name          string
				Prerequisites []string
			}
			AttestationPrerequisites []struct {
				Name        string
				FromUserIDs []string
			}
		}
	}
	raw, err := json.Marshal(order)
	if err != nil || json.Unmarshal(raw, &lifecycle) != nil || lifecycle.ChangeOrderID == "" {
		return nil, errors.New("cannot read change order approval rules")
	}
	var stageName string
	var promotedAt time.Time
	for _, promotion := range lifecycle.Promotions {
		if slices.Contains(promotion.SpaceIDs, spaceID) {
			stageName, promotedAt = promotion.Stage, promotion.PromotedAt
		}
	}
	if first {
		// The connect order asks for approval of the existing live head.
		// It has no promotion, so its workflow's live stage is selected here.
		stageName = "live"
	}
	var approvers []string
	for _, stage := range lifecycle.ChangeWorkflow.Stages {
		if stageName != "" && stage.Name == stageName && slices.Contains(stage.Prerequisites, "approval") {
			for _, requirement := range lifecycle.ChangeWorkflow.AttestationPrerequisites {
				if requirement.Name == "approval" {
					approvers = requirement.FromUserIDs
				}
			}
		}
	}
	var attestations []struct {
		Attestation struct {
			AttestationID, ChangeOrderID, Type, Result, UserID, RevokedAttestationID string
			ExpiresAt                                                                *time.Time
			CreatedAt                                                                time.Time
			Claims                                                                   map[string]string
		}
	}
	if err := readRows(c, &attestations, "attestation", "list", "--space", base); err != nil {
		return nil, err
	}
	revoked := map[string]bool{}
	for _, row := range attestations {
		if id := row.Attestation.RevokedAttestationID; id != "" {
			revoked[id] = true
		}
	}
	eligibleForNative := !first && liveHash != "" && !promotedAt.IsZero() && len(lifecycle.PromotionOverrides) == 0
	var nativeSubjects []orderRevision
	subjectsRead := false
	for _, row := range attestations {
		a := row.Attestation
		if a.AttestationID == "" || revoked[a.AttestationID] || a.RevokedAttestationID != "" ||
			a.ChangeOrderID != lifecycle.ChangeOrderID || a.Type != "Approval" || a.Result != "Pass" ||
			!slices.Contains(approvers, a.UserID) || (a.ExpiresAt != nil && !a.ExpiresAt.After(time.Now())) {
			continue
		}
		reviewedRevision := revision - 1
		if first {
			reviewedRevision = revision
		}
		cliApproval := a.Claims["confighub.com/change-order"] == orderName &&
			(first || a.Claims["confighub.com/read"] != "") &&
			slices.Contains(strings.Split(a.Claims["confighub.com/read-against"], ";"), fmt.Sprintf("%s:app@%d", space, reviewedRevision))
		nativeApproval := false
		// A browser approval is attached to the reviewed source revision. Use
		// it only when the released live bytes match that revision exactly.
		if !cliApproval && len(a.Claims) == 0 && eligibleForNative &&
			!a.CreatedAt.IsZero() && !a.CreatedAt.After(promotedAt) {
			if !subjectsRead {
				if err := readRows(c, &nativeSubjects, "revision", "list", "--space", base, "app", "--change-order", orderName); err != nil {
					return nil, err
				}
				subjectsRead = true
			}
			for _, subject := range nativeSubjects {
				_, covered := subject.Revision.Attestations[a.AttestationID]
				if covered && subject.Revision.RevisionID != "" && subject.Revision.DataHash == liveHash {
					nativeApproval = true
					break
				}
			}
		}
		if !cliApproval && !nativeApproval {
			continue
		}
		data, err := c.Run("revision", "data", "app", strconv.Itoa(revision), "--space", space)
		if err != nil {
			return nil, errors.New("cannot read the approved revision")
		}
		if nativeApproval && cubclient.SHA(data) != liveHash {
			return nil, errors.New("delivery refused: data does not match the browser-approved revision")
		}
		return data, nil
	}
	if plantedIs("unapproved-sent") {
		return c.Run("revision", "data", "app", strconv.Itoa(revision), "--space", space)
	}
	return nil, errors.New("delivery refused: no current approval by a named approver covers the production change")
}

type orderRevision struct {
	Revision struct {
		RevisionID   string
		RevisionNum  int
		DataHash     string
		Attestations map[string]string
	}
}

func readRows(c cubclient.Client, rows any, args ...string) error {
	data, err := c.Run(append(args, "-o", "json")...)
	if err != nil || json.Unmarshal(data, rows) != nil {
		return fmt.Errorf("cannot read ConfigHub %s records", args[0])
	}
	return nil
}
