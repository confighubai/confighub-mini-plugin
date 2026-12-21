package promote

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

// Copied is one environment's configuration saved in another hub.
type Copied struct {
	Source      string       `json:"source"`
	Destination string       `json:"destination"`
	Units       []CopiedUnit `json:"units"`
}

type CopiedUnit struct {
	Unit                    string `json:"unit"`
	SourceUnitID            string `json:"sourceUnitID"`
	SourceRevision          int    `json:"sourceRevision"`
	AdoptedProviderRevision int    `json:"adoptedProviderRevision,omitempty"`
	ContentSHA256           string `json:"contentSHA256"`
}

type revision struct {
	Num         int    `json:"num"`
	Description string `json:"reason"`
	UserID      string `json:"by"`
	CreatedAt   string `json:"at"`
}

// Snapshot saves a private copy of the app in another hub: the provider
// configuration each environment adopted, each environment's own configuration
// on top of it, and a readable record of where it came from and why each change
// was made. It is a copy. It does not synchronize, deliver, or move authority,
// and it writes nothing to the source hub. A name can be used once.
func (a App) Snapshot(dst cubclient.Client, name, reason string) ([]Copied, error) {
	if !slug.MatchString(name) || len(name) > 30 || strings.TrimSpace(reason) == "" {
		return nil, fmt.Errorf("a short name and a reason are required")
	}
	src := a.hub()
	from, err := src.Coordinate()
	if err != nil {
		return nil, err
	}
	to, err := dst.Coordinate()
	if err != nil {
		return nil, err
	}
	if from == to {
		return nil, fmt.Errorf("the copy must go to a different hub")
	}
	list := func(c cubclient.Client, args ...string) ([]map[string]any, error) {
		b, err := c.Run(append(args, "-o", "json")...)
		if err != nil {
			return nil, hubError(err)
		}
		var rows []map[string]any
		if err = json.Unmarshal(b, &rows); err != nil {
			return nil, err
		}
		for i, row := range rows {
			for _, kind := range []string{"Unit", "Revision"} {
				if nested, ok := row[kind].(map[string]any); ok {
					rows[i] = nested
				}
			}
		}
		return rows, nil
	}
	hash := func(data []byte) (string, error) {
		docs, err := documents(data)
		if err != nil {
			return "", err
		}
		sum, _ := canonical(docs)
		return sum, nil
	}

	// Read everything before writing anything.
	type unit struct {
		CopiedUnit
		data, base []byte
		history    []revision
	}
	read := map[string][]unit{}
	baseOf := map[string][]byte{}
	for _, space := range a.Stages {
		rows, err := list(src, "unit", "list", "--space", space)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			u := unit{CopiedUnit: CopiedUnit{Unit: cubclient.String(row, "Slug"), SourceUnitID: cubclient.String(row, "UnitID"), SourceRevision: cubclient.Number(row, "HeadRevisionNum")}}
			if u.data, err = src.Run("unit", "data", u.Unit, "--space", space); err != nil {
				return nil, hubError(err)
			}
			if u.ContentSHA256, err = hash(u.data); err != nil {
				return nil, err
			}
			if n := cubclient.Number(row, "UpstreamRevisionNum"); n > 0 {
				u.AdoptedProviderRevision = n
				if u.base, err = src.Run("revision", "data", u.Unit, fmt.Sprint(n), "--space", a.Base); err != nil {
					return nil, hubError(err)
				}
				if earlier, ok := baseOf[u.Unit]; ok && string(earlier) != string(u.base) {
					return nil, fmt.Errorf("the environments have adopted different provider revisions of %s; finish the rollout first", u.Unit)
				}
				baseOf[u.Unit] = u.base
			}
			revs, err := list(src, "revision", "list", u.Unit, "--space", space)
			if err != nil {
				return nil, err
			}
			for _, r := range revs {
				u.history = append(u.history, revision{cubclient.Number(r, "RevisionNum"), cubclient.String(r, "Description"), cubclient.String(r, "UserID"), cubclient.String(r, "CreatedAt")})
			}
			read[space] = append(read[space], u)
		}
	}

	run := func(in []byte, args ...string) error {
		_, err := dst.Input(in, args...)
		return hubError(err)
	}
	base, records := name+"-base", name+"-records"
	steps := [][]string{
		{"component", "create", name, "--annotation", "confighub-mini.source=" + from.ServerURL, "--quiet"},
		{"space", "create", base, "--component", name, "--variant", "base", "--quiet"},
		{"space", "create", records, "--annotation", "confighub-mini.component=" + name, "--quiet"},
	}
	for _, args := range steps {
		if err = run(nil, args...); err != nil {
			return nil, err
		}
	}
	for unitSlug, data := range baseOf {
		if err = run(data, "unit", "create", unitSlug, "-", "--space", base, "--change-desc", "Provider configuration as adopted at "+from.ServerURL, "--quiet"); err != nil {
			return nil, err
		}
	}
	var out []Copied
	provenance := []map[string]any{}
	for _, space := range a.Stages {
		dest := name + "-" + space
		if err = run(nil, "variant", "create", space, base, "--space-pattern", "template:"+dest, "--no-argo-app", "--change-desc", "Copy of "+space, "--quiet"); err != nil {
			return out, err
		}
		c := Copied{Source: space, Destination: dest}
		units := []map[string]any{}
		for _, u := range read[space] {
			verb := []string{"unit", "create", u.Unit, "-", "--space", dest, "--change-desc", reason, "--quiet"}
			if u.base != nil {
				// On top of the adopted provider configuration, so the copy records
				// this environment's differences as its own protected choices.
				verb = []string{"unit", "update", u.Unit, "-", "--space", dest, "--protect", "--change-desc", reason, "--quiet"}
			}
			if err = run(u.data, verb...); err != nil {
				return out, err
			}
			back, err := dst.Run("unit", "data", u.Unit, "--space", dest)
			if err != nil {
				return out, hubError(err)
			}
			if sum, err := hash(back); err != nil || sum != u.ContentSHA256 {
				return out, fmt.Errorf("the copy of %s/%s reads back differently", space, u.Unit)
			}
			c.Units = append(c.Units, u.CopiedUnit)
			units = append(units, map[string]any{"unit": u.CopiedUnit, "history": u.history})
		}
		provenance = append(provenance, map[string]any{"space": space, "copy": dest, "units": units})
		out = append(out, c)
	}
	note, _ := json.MarshalIndent(map[string]any{
		"source":       map[string]any{"hub": from.ServerURL, "organization": from.OrganizationID, "app": a.Name, "followed": a.Base},
		"capturedAt":   time.Now().UTC().Format(time.RFC3339),
		"reason":       reason,
		"environments": provenance,
		"what this is": "A private copy of selected configuration, with the revision reasons as they read at the source. It is not synchronized, delivers nothing, and does not move authority over the app.",
	}, "", "  ")
	record, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "copied-from"}, "data": map[string]any{"source.json": string(note)}})
	return out, run(record, "unit", "create", "copied-from", "-", "--space", records, "--change-desc", "Where this copy came from and why each change was made", "--quiet")
}
