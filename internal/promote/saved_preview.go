package promote

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

func savedSelectorFlag(flags *flag.FlagSet, name string) *string {
	var selector string
	flags.Func(name, "production settings as of a weekday, YYYY-MM-DD, timestamp, revision number or Tag:NAME", func(value string) error {
		selector = strings.TrimSpace(value)
		if selector == "" {
			return fmt.Errorf("choose a saved production revision, for example Friday")
		}
		return nil
	})
	return &selector
}

// A weekday means the end of its most recent completed occurrence in the
// caller's timezone. An exact instant includes a revision made at that instant.
func savedRevisionFilter(selector string, now time.Time) ([]string, error) {
	if n, err := strconv.Atoi(selector); err == nil && n > 0 {
		return []string{"--where", fmt.Sprintf("RevisionNum = %d", n)}, nil
	}
	if tag, ok := strings.CutPrefix(selector, "Tag:"); ok && tag != "" {
		return []string{"--tag", tag}, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, selector); err == nil {
		if t.After(now) {
			return nil, fmt.Errorf("%s is in the future", selector)
		}
		return []string{"--where", fmt.Sprintf("CreatedAt <= '%s'", t.UTC().Format(time.RFC3339Nano))}, nil
	}
	date, err := time.ParseInLocation("2006-01-02", selector, now.Location())
	if err != nil {
		found := false
		for day := time.Sunday; day <= time.Saturday; day++ {
			if strings.EqualFold(day.String(), selector) {
				back := (int(now.Weekday())-int(day)+6)%7 + 1
				date = time.Date(now.Year(), now.Month(), now.Day()-back, 0, 0, 0, 0, now.Location())
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("choose a past weekday, YYYY-MM-DD, timestamp with timezone, revision number or Tag:NAME")
		}
	}
	end := date.AddDate(0, 0, 1)
	if end.After(now) {
		return nil, fmt.Errorf("%s has not ended yet; use a timestamp with timezone for a specific instant", selector)
	}
	return []string{"--where", fmt.Sprintf("CreatedAt < '%s'", end.UTC().Format(time.RFC3339Nano))}, nil
}

type savedProduction struct {
	UnitID, RevisionID string
	Number             int
}

func savedProductionAt(c cubclient.Client, app, selector string) (savedProduction, error) {
	var saved savedProduction
	filter, err := savedRevisionFilter(selector, time.Now())
	if err != nil {
		return saved, err
	}
	space := app + "-live"
	units, err := rows(c, "unit", "list", "--space", space)
	if err != nil {
		return saved, err
	}
	if len(units) != 1 {
		return saved, fmt.Errorf("a saved-settings preview needs one app.env Unit in %s; found %d Units", space, len(units))
	}
	unit := object(units[0], "Unit")
	if cubclient.String(unit, "Slug") != "app" || cubclient.String(unit, "ToolchainType") != "AppConfig/Env" {
		return saved, fmt.Errorf("%s does not hold an env-file app", space)
	}
	if err := MayDeliver(c, space, "saved production settings cannot be opened"); err != nil {
		return saved, err
	}
	saved.UnitID = cubclient.String(unit, "UnitID")
	if saved.UnitID == "" {
		return saved, fmt.Errorf("cannot identify the settings Unit in %s", space)
	}
	// The cutoff applies on the server before the limit. A tag should identify
	// one revision of this Unit; fetch a second only to detect ambiguity.
	limit := "1"
	if filter[0] == "--tag" {
		limit = "2"
	}
	args := []string{"revision", "list", saved.UnitID, "--space", space, "--order-by", "DESC:RevisionNum", "--limit", limit}
	revs, err := rows(c, append(args, filter...)...)
	if err != nil {
		return saved, err
	}
	if len(revs) > 1 {
		return saved, fmt.Errorf("%s identifies multiple revisions of %s/app; choose a revision number", selector, space)
	}
	if len(revs) == 1 {
		rev := object(revs[0], "Revision")
		if cubclient.String(rev, "UnitID") == saved.UnitID && cubclient.Number(rev, "DataSize") > 0 {
			saved.Number, saved.RevisionID = cubclient.Number(rev, "RevisionNum"), cubclient.String(rev, "RevisionID")
		}
	}
	if saved.Number == 0 || saved.RevisionID == "" {
		return saved, fmt.Errorf("no saved settings for %s/app at %q", space, selector)
	}
	return saved, nil
}

// Create an empty variant first so the current live values, delivery target
// and production workflow never appear in the new environment.
func makeSavedTry(c cubclient.Client, app, name, selector string) error {
	saved, err := savedProductionAt(c, app, selector)
	if err != nil {
		return err
	}
	source, variant := app+"-live", tryPrefix+name
	space := app + "-" + variant
	created, err := c.Object("Space", "space", "create", space, "--component", app, "--variant", variant, "--upstream-space", source)
	if err != nil {
		return hubError(err)
	}
	id := cubclient.String(created, "SpaceID")
	if id == "" {
		return fmt.Errorf("could not identify the new variant %s", space)
	}
	why := fmt.Sprintf("Preview %s/app revision %d", source, saved.Number)
	if _, err := c.Run("unit", "create", "--space", id, "app", "--upstream-unit", saved.UnitID, "--upstream-revision", "Revision:"+saved.RevisionID, "--toolchain", "AppConfig/Env", "--change-desc", why); err != nil {
		// A non-recursive delete cannot erase someone else's work in this space.
		if _, cleanup := c.Run("space", "delete", id); cleanup != nil {
			return fmt.Errorf("could not finish %s: %v; inspect the new Space before retrying: %w", space, hubError(err), hubError(cleanup))
		}
		return hubError(err)
	}
	fmt.Printf("Saved %s from %s/app revision %d. Open it with cub mini preview --try %s.\n", space, source, saved.Number, name)
	return nil
}
