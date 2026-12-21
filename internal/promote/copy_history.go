package promote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

const (
	copyHistoryFormat     = "cub-mini-history/1"
	copyHistoryFileName   = "history.json"
	copyHistoryCountKey   = "confighub-mini.history-count"
	copyHistorySHA256Key  = "confighub-mini.history-sha256"
	maxCopyHistoryPerUnit = 100
	maxCopyHistoryDescLen = 240
)

// copyRevision is a compact record of one revision of a Unit in the hub it was
// copied from. It is stored in history.json inside copy archives and attested
// on the destination Unit with a count and SHA-256 digest on graduation.
type copyRevision struct {
	Revision    int    `json:"revision"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"createdAt,omitempty"`
	Creator     string `json:"creator,omitempty"`
	Approver    string `json:"approver,omitempty"`
}

type copyHistoryFile struct {
	Format string            `json:"format"`
	Units  []copyUnitHistory `json:"units,omitempty"`
}

type copyUnitHistory struct {
	Space   string         `json:"space"`
	Unit    string         `json:"unit"`
	UnitID  string         `json:"unitId,omitempty"`
	SHA256  string         `json:"sha256,omitempty"`
	History []copyRevision `json:"history"`
}

type rawCopyRevision struct {
	rev    copyRevision
	userID string
	attIDs []string
}

// loadSpaceHistory captures compact per-unit revision history when reading a
// Space from a hub. Hubs or endpoints that do not expose revision history
// leave History empty without failing the copy.
func loadSpaceHistory(src cubclient.Client, s *copySpace) {
	if s == nil || len(s.Units) == 0 {
		return
	}
	var users map[string]string
	var usersLoaded bool
	ensureUsers := func() map[string]string {
		if !usersLoaded {
			users = historyUsers(src)
			usersLoaded = true
		}
		return users
	}

	var approvals map[string]string
	var approvalsLoaded bool
	ensureApprovals := func() map[string]string {
		if !approvalsLoaded {
			approvals = historyApprovals(src, s.Slug, ensureUsers())
			approvalsLoaded = true
		}
		return approvals
	}

	for i := range s.Units {
		raw := readUnitHistoryRaw(src, s, s.Units[i])
		if len(raw) == 0 {
			continue
		}
		revs := make([]copyRevision, 0, len(raw))
		for _, item := range raw {
			rev := item.rev
			if rev.Creator == "" && item.userID != "" {
				if name := ensureUsers()[item.userID]; name != "" {
					rev.Creator = name
				} else {
					rev.Creator = item.userID
				}
			} else if rev.Creator != "" && item.userID != "" && rev.Creator == item.userID {
				if name := ensureUsers()[item.userID]; name != "" {
					rev.Creator = name
				}
			}
			if rev.Approver == "" && len(item.attIDs) > 0 {
				appMap := ensureApprovals()
				var approvers []string
				seen := map[string]bool{}
				for _, id := range item.attIDs {
					if name := appMap[id]; name != "" && !seen[name] {
						seen[name] = true
						approvers = append(approvers, name)
					}
				}
				sort.Strings(approvers)
				rev.Approver = strings.Join(approvers, "; ")
			}
			revs = append(revs, rev)
		}
		s.Units[i].History = normalizeCopyHistory(revs)
	}
}

func readUnitHistoryRaw(src cubclient.Client, s *copySpace, cu copyUnit) []rawCopyRevision {
	if out, err := src.Run("revision", "list", "--space", s.Slug, cu.Slug, "-o", "json"); err == nil {
		if revs := decodeCopyRevisions(out); len(revs) > 0 {
			return revs
		}
	}
	if s.ID != "" && cu.ID != "" {
		if out, err := src.Run("api", "GET", "space/"+s.ID+"/unit/"+cu.ID+"/revisions"); err == nil {
			if revs := decodeCopyRevisions(out); len(revs) > 0 {
				return revs
			}
		}
	}
	if out, err := src.Run("unit", "rev", "list", "--space", s.Slug, cu.Slug, "-o", "json"); err == nil {
		if revs := decodeCopyRevisions(out); len(revs) > 0 {
			return revs
		}
	}
	return nil
}

func decodeCopyRevisions(raw []byte) []rawCopyRevision {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var list []map[string]any
	if err := json.Unmarshal(trimmed, &list); err != nil {
		var wrapper map[string]any
		if err := json.Unmarshal(trimmed, &wrapper); err != nil {
			return nil
		}
		for _, k := range []string{"Revisions", "revisions", "Items", "items", "Results", "results"} {
			if arr, ok := wrapper[k].([]any); ok {
				for _, el := range arr {
					if m, ok := el.(map[string]any); ok {
						list = append(list, m)
					}
				}
				break
			}
		}
	}
	var out []rawCopyRevision
	for _, row := range list {
		rev := row
		if inner, ok := row["Revision"].(map[string]any); ok && inner != nil {
			rev = inner
		}
		num := firstRevisionInt(rev, "RevisionNum", "revisionNum", "Revision", "revision")
		if num <= 0 {
			continue
		}
		desc := compactHistoryDescription(firstRevisionString(rev, "Description", "description", "ChangeDescription", "changeDescription", "Reason", "reason"))
		created := strings.TrimSpace(firstRevisionString(rev, "CreatedAt", "createdAt", "Timestamp", "timestamp", "When", "when"))
		userID := strings.TrimSpace(firstRevisionString(rev, "UserID", "userId"))
		creator := strings.TrimSpace(firstRevisionString(rev, "Creator", "creator", "CreatedBy", "createdBy", "Username", "username", "UserName", "userName"))
		if creator == "" {
			creator = extractUserName(rev["User"])
		}
		if creator == "" {
			creator = extractUserName(row["User"])
		}
		if creator == "" {
			creator = userID
		}
		approver := strings.TrimSpace(firstRevisionString(rev, "Approver", "approver", "ApprovedBy", "approvedBy"))
		if approver == "" {
			approver = extractUserName(row["Approver"])
		}
		var attIDs []string
		if atts, ok := rev["Attestations"].(map[string]any); ok {
			for id := range atts {
				if id != "" {
					attIDs = append(attIDs, id)
				}
			}
			sort.Strings(attIDs)
		}
		out = append(out, rawCopyRevision{
			rev: copyRevision{
				Revision:    num,
				Description: desc,
				CreatedAt:   created,
				Creator:     creator,
				Approver:    approver,
			},
			userID: userID,
			attIDs: attIDs,
		})
	}
	return out
}

func firstRevisionInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			if int(v) > 0 {
				return int(v)
			}
		case int:
			if v > 0 {
				return v
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

func firstRevisionString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func extractUserName(v any) string {
	switch u := v.(type) {
	case string:
		return strings.TrimSpace(u)
	case map[string]any:
		return strings.TrimSpace(firstRevisionString(u, "Username", "username", "Slug", "slug", "DisplayName", "displayName", "Email", "email", "UserID", "userId"))
	}
	return ""
}

func compactHistoryDescription(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > maxCopyHistoryDescLen {
		return string(runes[:maxCopyHistoryDescLen-3]) + "..."
	}
	return s
}

func historyUsers(src cubclient.Client) map[string]string {
	users := map[string]string{}
	if found, err := rows(src, "user", "list"); err == nil {
		for _, r := range found {
			u := r
			if inner, ok := r["User"].(map[string]any); ok && inner != nil {
				u = inner
			}
			id := cubclient.String(u, "UserID")
			name := firstRevisionString(u, "Username", "DisplayName", "Email")
			if id != "" && name != "" {
				users[id] = name
			}
		}
	}
	if found, err := rows(src, "serviceaccount", "list"); err == nil {
		for _, r := range found {
			sa := r
			if inner, ok := r["ServiceAccount"].(map[string]any); ok && inner != nil {
				sa = inner
			}
			id := cubclient.String(sa, "UserID")
			slug := cubclient.String(sa, "Slug")
			if id != "" && slug != "" {
				users[id] = slug
			}
		}
	}
	return users
}

func historyApprovals(src cubclient.Client, space string, users map[string]string) map[string]string {
	found, err := rows(src, "attestation", "list", "--space", space)
	if err != nil {
		return nil
	}
	revoked := map[string]bool{}
	var all []map[string]any
	for _, r := range found {
		a := r
		if inner, ok := r["Attestation"].(map[string]any); ok && inner != nil {
			a = inner
		}
		all = append(all, a)
		if id := cubclient.String(a, "RevokedAttestationID"); id != "" {
			revoked[id] = true
		}
	}
	out := map[string]string{}
	for _, a := range all {
		id := cubclient.String(a, "AttestationID")
		if id == "" || revoked[id] || cubclient.String(a, "RevokedAttestationID") != "" {
			continue
		}
		if cubclient.String(a, "Type") != "Approval" || cubclient.String(a, "Result") == "Fail" {
			continue
		}
		approver := firstRevisionString(a, "Approver", "Username")
		if approver == "" {
			uid := cubclient.String(a, "UserID")
			if name := users[uid]; name != "" {
				approver = name
			} else {
				approver = uid
			}
		}
		if approver != "" {
			out[id] = approver
		}
	}
	return out
}

// normalizeCopyHistory deduplicates by revision number, sorts oldest-to-newest,
// compacts descriptions, and bounds to maxCopyHistoryPerUnit.
func normalizeCopyHistory(revs []copyRevision) []copyRevision {
	if len(revs) == 0 {
		return nil
	}
	byNum := map[int]copyRevision{}
	for _, r := range revs {
		if r.Revision <= 0 {
			continue
		}
		r.Description = compactHistoryDescription(r.Description)
		r.CreatedAt = strings.TrimSpace(r.CreatedAt)
		r.Creator = strings.TrimSpace(r.Creator)
		r.Approver = strings.TrimSpace(r.Approver)
		if prev, ok := byNum[r.Revision]; ok {
			if r.Description == "" {
				r.Description = prev.Description
			}
			if r.CreatedAt == "" {
				r.CreatedAt = prev.CreatedAt
			}
			if r.Creator == "" {
				r.Creator = prev.Creator
			}
			if r.Approver == "" {
				r.Approver = prev.Approver
			}
		}
		byNum[r.Revision] = r
	}
	if len(byNum) == 0 {
		return nil
	}
	out := make([]copyRevision, 0, len(byNum))
	for _, r := range byNum {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Revision < out[j].Revision
	})
	if len(out) > maxCopyHistoryPerUnit {
		out = out[len(out)-maxCopyHistoryPerUnit:]
	}
	return out
}

// historySHA256 computes a deterministic SHA-256 hex digest of a Unit's
// normalized revision history.
func historySHA256(revs []copyRevision) string {
	norm := normalizeCopyHistory(revs)
	if len(norm) == 0 {
		return ""
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func marshalCopyHistory(b copyBundle) ([]byte, error) {
	doc := copyHistoryFile{Format: copyHistoryFormat}
	for _, s := range b.Spaces {
		for _, u := range s.Units {
			hist := normalizeCopyHistory(u.History)
			if len(hist) == 0 {
				continue
			}
			doc.Units = append(doc.Units, copyUnitHistory{
				Space:   s.Slug,
				Unit:    u.Slug,
				UnitID:  u.ID,
				SHA256:  historySHA256(hist),
				History: hist,
			})
		}
	}
	sort.Slice(doc.Units, func(i, j int) bool {
		if doc.Units[i].Space != doc.Units[j].Space {
			return doc.Units[i].Space < doc.Units[j].Space
		}
		return doc.Units[i].Unit < doc.Units[j].Unit
	})
	return json.MarshalIndent(doc, "", "  ")
}

func applyCopyHistory(b *copyBundle, raw []byte) error {
	var doc copyHistoryFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("decode %s: %w", copyHistoryFileName, err)
	}
	if doc.Format != "" && doc.Format != copyHistoryFormat {
		return fmt.Errorf("unsupported %s format %q", copyHistoryFileName, doc.Format)
	}
	byPath := map[string][]copyRevision{}
	byID := map[string][]copyRevision{}
	for _, u := range doc.Units {
		hist := normalizeCopyHistory(u.History)
		if len(hist) == 0 {
			continue
		}
		byPath[u.Space+"\x00"+u.Unit] = hist
		if u.UnitID != "" {
			byID[u.UnitID] = hist
		}
	}
	for i := range b.Spaces {
		s := &b.Spaces[i]
		for j := range s.Units {
			u := &s.Units[j]
			if hist, ok := byPath[s.Slug+"\x00"+u.Slug]; ok {
				u.History = hist
			} else if u.ID != "" {
				if hist, ok := byID[u.ID]; ok {
					u.History = hist
				}
			}
		}
	}
	return nil
}

func isCopyHistoryAnnotation(key string) bool {
	return key == copyHistoryCountKey || key == copyHistorySHA256Key
}

// unitAnnotations returns u.Annotations augmented with concise pre-graduation
// revision history attestation annotations when u.History is present.
func unitAnnotations(u copyUnit) map[string]string {
	hist := normalizeCopyHistory(u.History)
	if len(hist) == 0 {
		return u.Annotations
	}
	out := make(map[string]string, len(u.Annotations)+2)
	for k, v := range u.Annotations {
		out[k] = v
	}
	out[copyHistoryCountKey] = strconv.Itoa(len(hist))
	out[copyHistorySHA256Key] = historySHA256(hist)
	return out
}

// replayUnitHistory sends compact pre-graduation revision records to a
// destination hub's native history-import API when available. Older servers
// that do not yet expose /revisions/import fail silently so copy keeps the
// confighub-mini.history-* attestations without aborting graduation.
func replayUnitHistory(dst cubclient.Client, spaceSlug, unitSlug string, revs []copyRevision, tmpDir string) bool {
	norm := normalizeCopyHistory(revs)
	if len(norm) == 0 {
		return false
	}
	payload := struct {
		Format  string         `json:"format"`
		History []copyRevision `json:"history"`
	}{
		Format:  copyHistoryFormat,
		History: norm,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	reqFile := filepath.Join(tmpDir, "revisions-"+unitSlug+".json")
	if err := os.WriteFile(reqFile, raw, 0o600); err != nil {
		return false
	}
	if _, err := dst.Run("api", "POST", "space/"+spaceSlug+"/unit/"+unitSlug+"/revisions/import", "--filename", reqFile); err != nil {
		return false
	}
	return true
}
