package promote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
)

// Changes go up only by being offered. A hub whose work comes from another
// hub, its parent, never writes into the parent's Spaces: it writes each Unit
// it changed into a Space of offers in the parent, one for each hub that
// offers, and someone there takes the offer, which merges it keeping the
// parent's own changes, or declines it. The hub that offered reads back what
// became of each offer.

// Labels and annotations an offer carries.
const (
	offerFrom   = "OfferFrom"   // on the Space of offers: the offering hub, short
	offerSpace  = "OfferSpace"  // on an offer: the Space it is for
	offerUnit   = "OfferUnit"   // on an offer: the Unit it is for
	offerSource = "OfferSource" // the name the parent knows the offering hub by, which merges are made under
	offerState  = "OfferState"  // open, taken or declined
)

// offersSpace is the Space of offers in a parent for the hub at this
// coordinate, named by a short digest of the hub's address and organization,
// which may be any text.
func offersSpace(hub cubclient.Coordinate) string {
	sum := sha256.Sum256([]byte(hub.ServerURL + "\x00" + hub.OrganizationID))
	return "offers-" + hex.EncodeToString(sum[:])[:12]
}

// EnsureOffersSpace makes, in a parent, the Space of offers for the hub at this
// coordinate, when it has none.
func EnsureOffersSpace(there cubclient.Client, hub cubclient.Coordinate) error {
	space := offersSpace(hub)
	if _, err := there.Run("space", "get", space); err == nil {
		return nil
	}
	_, err := there.Run("space", "create", space, "--label", offerFrom+"="+strings.TrimPrefix(space, "offers-"),
		"--annotation", "OfferFromServer="+hub.ServerURL, "--annotation", "OfferFromOrganization="+hub.OrganizationID)
	return hubError(err)
}

// OffersSpace is the Space of offers in a parent for the hub at this coordinate.
func OffersSpace(hub cubclient.Coordinate) string { return offersSpace(hub) }

// Offer offers what has changed here, in the Spaces made from a base, to the
// hub this hub's work comes from.
func Offer(cub string, args []string) error {
	journal.CountFlow("C4")
	flags := words.NewFlags("offer")
	to := flags.String("to-context", "", "the cub context of the hub this hub's work comes from")
	reason := flags.String("change-desc", "", "why these changes should be taken there (required)")
	dry := flags.Bool("dry-run", false, "say what would be offered, and write nothing")
	status := flags.Bool("status", false, "say what became of each offer made from here")
	var components []string
	for rest := args; ; {
		if err := words.Parse(flags, rest); err != nil {
			return err
		}
		if rest = flags.Args(); len(rest) == 0 {
			break
		}
		components = append(components, strings.Split(rest[0], ",")...)
		rest = rest[1:]
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	switch {
	case config == "" || context == "":
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	case *to == "":
		return fmt.Errorf("name the hub this hub's work comes from: cub mini offer --to-context NAME")
	case !*status && !*dry && strings.TrimSpace(*reason) == "":
		return fmt.Errorf("say why, for whoever takes it there: --change-desc \"...\"")
	}
	here := cubclient.Client{Cub: cub, Config: config, Context: context}
	there := cubclient.Client{Cub: cub, Config: config, Context: *to}
	me, err := here.Coordinate()
	if err != nil {
		return hubError(err)
	}
	parent, err := there.Coordinate()
	if err != nil {
		return hubError(err)
	}
	space := offersSpace(me)
	if *status {
		return offerStatus(there, space, *to)
	}
	hereComponents, err := readComponents(here)
	if err != nil {
		return err
	}
	thereComponents, err := readComponents(there)
	if err != nil {
		return err
	}
	if len(components) == 0 {
		for slug, c := range hereComponents {
			if cameFrom(c.Annotations, parent) {
				components = append(components, slug)
			}
		}
		sort.Strings(components)
	}
	for _, slug := range components {
		if !cameFrom(hereComponents[slug].Annotations, parent) {
			return fmt.Errorf("%s does not come from %s; after copying it up, make %s its parent: cub mini connect --to-context %s %s", slug, *to, *to, *to, slug)
		}
	}
	if len(components) == 0 {
		return fmt.Errorf("nothing here comes from %s; after copying work up, make %s its parent: cub mini connect --to-context %s", *to, *to, *to)
	}
	mine, _, err := readHub(here, context, "", components, nil)
	if err != nil {
		return err
	}
	theirs, _, err := readHub(there, *to, "", components, nil)
	if err != nil {
		return err
	}
	theirUnits := map[string]copyUnit{}
	for _, s := range theirs.Spaces {
		for _, u := range s.Units {
			theirUnits[s.Slug+"/"+u.Slug] = u
		}
	}
	type offer struct {
		space, component string
		unit             copyUnit
	}
	var offers []offer
	for _, s := range mine.Spaces {
		// The base is the parent's to change; what is offered is what was
		// changed here, in the Spaces made from it.
		if s.Upstream == "" {
			continue
		}
		for _, u := range s.Units {
			t, ok := theirUnits[s.Slug+"/"+u.Slug]
			switch {
			case !ok:
				fmt.Printf("%-34s %s: not in %s; new Units go up with cub mini copy\n", s.Slug, u.Slug, *to)
			case bytes.Equal(bytes.TrimSpace(t.Data), bytes.TrimSpace(u.Data)):
			default:
				offers = append(offers, offer{s.Slug, s.Component, u})
			}
		}
	}
	if len(offers) == 0 {
		fmt.Printf("Nothing here differs from %s; there is nothing to offer.\n", *to)
		return nil
	}
	for _, o := range offers {
		fmt.Printf("%-34s %s: offered to %s, for %s/%s\n", o.space, o.unit.Slug, *to, o.space, o.unit.Slug)
	}
	if *dry {
		fmt.Println("Nothing was written.")
		return nil
	}
	if err := EnsureOffersSpace(there, me); err != nil {
		return err
	}
	existing, err := rows(there, "unit", "list", "--space", space)
	if err != nil {
		return err
	}
	// An offer is found by what it is for: cub may write its name otherwise.
	have := map[string]string{}
	for _, r := range existing {
		u := object(r, "Unit")
		l := strings2(object(u, "Labels"))
		have[l[offerSpace]+"/"+l[offerUnit]] = cubclient.String(u, "Slug")
	}
	dir, err := os.MkdirTemp("", "cub-mini-offer-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	now := time.Now().UTC().Format(time.RFC3339)
	written := 0
	for _, o := range offers {
		name, offered := have[o.space+"/"+o.unit.Slug]
		if !offered {
			name = o.space + "-" + o.unit.Slug
		}
		if offered {
			// Offered already, as it is: nothing new to say.
			if was, err := there.Run("unit", "data", name, "--space", space); err == nil && bytes.Equal(bytes.TrimSpace(was), bytes.TrimSpace(o.unit.Data)) {
				fmt.Printf("%-34s %s: offered already, as it is\n", o.space, o.unit.Slug)
				continue
			}
		}
		written++
		file := filepath.Join(dir, name+".yaml")
		if err := os.WriteFile(file, o.unit.Data, 0o600); err != nil {
			return err
		}
		desc := strings.TrimSpace(*reason)
		if r := plainReason(o.unit.Reason); r != "" && r != desc {
			desc += "; last change here: " + r
		}
		if len(desc) > 240 {
			desc = desc[:240]
		}
		source := thereComponents[o.component].Annotations["CopySource"]
		meta := []string{"--label", offerSpace + "=" + o.space, "--label", offerUnit + "=" + o.unit.Slug,
			"--annotation", offerSource + "=" + source, "--annotation", offerState + "=open", "--annotation", "OfferedAt=" + now,
			"--change-desc", desc}
		var args []string
		if offered {
			args = append([]string{"unit", "update", name, file, "--space", space}, meta...)
		} else {
			args = append([]string{"unit", "create", "--space", space, name, file}, meta...)
			if o.unit.Toolchain != "" {
				args = append(args, "--toolchain", o.unit.Toolchain)
			}
		}
		if _, err := there.Run(args...); err != nil {
			return hubError(err)
		}
	}
	if written == 0 {
		return nil
	}
	fmt.Printf("\n%s in the Space %s there, for someone who may change the work there to take or decline, with: cub mini offers\nWhat became of them, from here:\n  cub mini offer --to-context %s --status\n", words.Count(written, "offer"), space, *to)
	return nil
}

// offerStatus says what became of each offer made from here.
func offerStatus(there cubclient.Client, space, name string) error {
	if _, err := there.Run("space", "get", space); err != nil {
		fmt.Printf("No offers from here in %s.\n", name)
		return nil
	}
	list, err := rows(there, "unit", "list", "--space", space)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Printf("No offers from here in %s.\n", name)
	}
	for _, r := range list {
		u := object(r, "Unit")
		a := strings2(object(u, "Annotations"))
		l := strings2(object(u, "Labels"))
		fmt.Printf("%-10s %s/%s  offered %s\n", a[offerState], l[offerSpace], l[offerUnit], a["OfferedAt"])
	}
	return nil
}

// Offers lists the offers made to this hub, and takes or declines one. Taking
// one merges it into the Unit it is for, keeping the changes made here since
// that Unit last came from the hub that offered it.
func Offers(cub string, args []string) error {
	flags := words.NewFlags("offers")
	take := flags.String("take", "", "take this offer, named as SPACE/UNIT from the list")
	decline := flags.String("decline", "", "decline this offer, named as SPACE/UNIT from the list")
	reason := flags.String("change-desc", "", "why it is taken or declined")
	dry := flags.Bool("dry-run", false, "with --take: show what it would change, and write nothing")
	if err := words.Parse(flags, args); err != nil {
		return err
	}
	config, context := os.Getenv("CUB_CONFIG"), os.Getenv("CUB_CONTEXT")
	if config == "" || context == "" {
		return fmt.Errorf("CUB_CONFIG and CUB_CONTEXT must say which hub to use")
	}
	c := cubclient.Client{Cub: cub, Config: config, Context: context}
	if *take == "" && *decline == "" {
		spaces, err := rows(c, "space", "list", "--where", "Slug LIKE 'offers-%'")
		if err != nil {
			return err
		}
		n := 0
		for _, sr := range spaces {
			sp := object(sr, "Space")
			slug := cubclient.String(sp, "Slug")
			units, err := rows(c, "unit", "list", "--space", slug)
			if err != nil {
				return err
			}
			for _, r := range units {
				u := object(r, "Unit")
				a, l := strings2(object(u, "Annotations")), strings2(object(u, "Labels"))
				fmt.Printf("%-10s %s/%s  for %s/%s, from %s: %s\n", a[offerState], slug, cubclient.String(u, "Slug"), l[offerSpace], l[offerUnit], a[offerSource], plainReason(cubclient.String(u, "LastChangeDescription")))
				n++
			}
		}
		if n == 0 {
			fmt.Println("No offers here.")
		} else {
			fmt.Println("\nTake one: cub mini offers --take SPACE/UNIT --change-desc WHY   (--dry-run first shows what it changes)\nDecline one: cub mini offers --decline SPACE/UNIT --change-desc WHY")
		}
		return nil
	}
	if *take != "" {
		journal.CountFlow("C4")
	}
	name, state := *take, "taken"
	if name == "" {
		name, state = *decline, "declined"
	}
	space, unit, ok := strings.Cut(name, "/")
	if !ok {
		return fmt.Errorf("name the offer as SPACE/UNIT, as cub mini offers lists it")
	}
	o, err := c.Object("Unit", "unit", "get", unit, "--space", space)
	if err != nil {
		return hubError(err)
	}
	a, l := strings2(object(o, "Annotations")), strings2(object(o, "Labels"))
	if a[offerState] != "open" {
		return fmt.Errorf("%s is %s, not open", name, a[offerState])
	}
	why := strings.TrimSpace(*reason)
	var left []string
	if state == "taken" {
		taken, notTaken, err := takeOffer(c, cub, space, unit, l[offerSpace], l[offerUnit], a[offerSource], plainReason(cubclient.String(o, "LastChangeDescription")), why, *dry)
		if err != nil {
			return err
		}
		if *dry {
			fmt.Println("Nothing was written.")
			return nil
		}
		if taken == 0 && len(notTaken) > 0 {
			return fmt.Errorf("nothing of %s could be taken; it stays open", name)
		}
		left = notTaken
	}
	mark := []string{"unit", "update", "--patch", unit, "--space", space, "--annotation", offerState + "=" + state,
		"--annotation", "OfferDecidedAt=" + time.Now().UTC().Format(time.RFC3339)}
	if why != "" {
		// cub splits a flag's values on commas.
		mark = append(mark, "--annotation", "OfferDecision="+strings.ReplaceAll(why, ",", ";"))
	}
	if len(left) > 0 {
		mark = append(mark, "--annotation", "OfferNotTaken="+strings.ReplaceAll(strings.Join(left, "; "), ",", ";"))
	}
	if _, err := c.Run(mark...); err != nil {
		return hubError(err)
	}
	fmt.Printf("%s %s.\n", name, state)
	return nil
}

// takeOffer sets in the Unit an offer is for each value the offering hub
// changed since this hub last had its version of it, as "cub mini set" does,
// with the offer's reason. A value changed here too since then, to something
// else, is left as it is, and named. It returns how many values it set, and
// those it did not.
func takeOffer(c cubclient.Client, cub, space, unit, toSpace, toUnit, from, offered, why string, dry bool) (int, []string, error) {
	sp, err := c.Object("Space", "space", "get", toSpace)
	if err != nil {
		return 0, nil, hubError(err)
	}
	u, err := c.Object("Unit", "unit", "get", toUnit, "--space", toSpace)
	if err != nil {
		return 0, nil, hubError(err)
	}
	component := cubclient.String(object(sp, "Labels"), "Component")
	if comp, err := c.Object("Component", "component", "get", cubclient.String(sp, "ComponentID")); err == nil {
		component = cubclient.String(comp, "Slug")
	}
	variant := cubclient.String(object(sp, "Labels"), "Variant")
	name := "offer.yaml"
	if strings.HasPrefix(cubclient.String(u, "ToolchainType"), "AppConfig/Env") {
		name = "offer.env"
	}
	var read reader = func(args ...string) (map[string]string, []byte, error) {
		b, err := c.Run(args...)
		if err != nil {
			return nil, nil, hubError(err)
		}
		values, ok := journal.Flat(name, b)
		if !ok {
			return nil, nil, fmt.Errorf("%s/%s is not read as values", toSpace, toUnit)
		}
		return values, b, nil
	}
	offer, offerData, err := read("unit", "data", unit, "--space", space)
	if err != nil {
		return 0, nil, err
	}
	now, _, err := read("unit", "data", toUnit, "--space", toSpace)
	if err != nil {
		return 0, nil, err
	}
	// What the hub that offers last sent: its previous offer of this Unit,
	// taken or not, or else the version copied from it. A value is its change
	// only where the offer differs from that; the Unit here may since have
	// changed in ways that hub has not seen.
	before, err := lastSent(c, read, space, unit, toSpace, toUnit, offerData)
	if err != nil {
		return 0, nil, err
	}
	// What this Unit was made from here: the offering hub may have taken a
	// later version of it, which then rides in its offer.
	base, baseSpace := upstreamValues(c, read, u)
	paths := map[string]bool{}
	for p := range offer {
		paths[p] = true
	}
	for p := range before {
		paths[p] = true
	}
	var order []string
	for p := range paths {
		order = append(order, p)
	}
	sort.Strings(order)
	type change struct{ path, from, to string }
	var take []change
	var left []string
	for _, p := range order {
		o, b, n := offer[p], before[p], now[p]
		switch {
		case o == b || o == n:
		case base != nil && base[p] == o && base[p] != n:
			// The offering hub has this value because this hub's base does;
			// it is not the offer's change. Taking it is a promotion.
			left = append(left, fmt.Sprintf("%s (%s, from %s here, which %s has not taken: not part of the offer; to take it, cub mini promote %s)", p, o, baseSpace, toSpace, toSpace))
		case n != b:
			left = append(left, fmt.Sprintf("%s (changed here too: %s, offered %s)", p, n, o))
		default:
			take = append(take, change{p, n, o})
		}
	}
	dir, err := os.MkdirTemp("", "cub-mini-offer-")
	if err != nil {
		return 0, nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, name)
	if err := os.WriteFile(file, offerData, 0o600); err != nil {
		return 0, nil, err
	}
	kind := journal.Kind(name, offerData)
	desc := "Taken from an offer by " + from + ": " + offered
	if why != "" {
		desc = why + " (offered by " + from + ": " + offered + ")"
	}
	if len(desc) > 240 {
		desc = desc[:240]
	}
	fmt.Printf("%s/%s, from the offer:\n", toSpace, toUnit)
	if len(take) == 0 && len(left) == 0 {
		fmt.Println("    nothing to take: it is here already")
	}
	set := 0
	for _, ch := range take {
		words, why := journal.SetArgsTo(journal.KeepFile{File: name, Path: file, Kind: kind}, journal.Value{Path: ch.path, Old: ch.from, New: ch.to})
		if why != "" {
			left = append(left, ch.path+" ("+why+")")
			continue
		}
		fmt.Printf("    %s  %s → %s\n", ch.path, ch.from, ch.to)
		if dry {
			continue
		}
		args := append(append([]string{component}, words...), "--variant", variant, "--unit", toUnit, "--change-desc", desc)
		if err := Set(cub, args); err != nil {
			left = append(left, ch.path+" ("+strings.SplitN(strings.TrimSpace(err.Error()), "\n", 2)[0]+")")
			continue
		}
		set++
	}
	for _, l := range left {
		fmt.Printf("    not taken: %s\n", l)
	}
	return set, left, nil
}

// upstreamValues reads the Unit a Unit was made from, here, and names its
// Space; nil when it was made from none.
func upstreamValues(c cubclient.Client, read reader, u cubclient.Object) (map[string]string, string) {
	id := cubclient.String(u, "UpstreamUnitID")
	if id == "" {
		return nil, ""
	}
	found, err := rows(c, "unit", "list", "--space", "*", "--where", "UnitID = '"+id+"'")
	if err != nil || len(found) != 1 {
		return nil, ""
	}
	space := cubclient.String(object(found[0], "Space"), "Slug")
	values, _, err := read("unit", "data", cubclient.String(object(found[0], "Unit"), "Slug"), "--space", space)
	if err != nil {
		return nil, ""
	}
	return values, space
}

// plainReason is a change's description without the functions cub adds to it.
func plainReason(desc string) string {
	if i := strings.Index(desc, "| Functions:"); i >= 0 {
		desc = desc[:i]
	}
	return strings.TrimSpace(desc)
}

type reader func(args ...string) (map[string]string, []byte, error)

// lastSent is what the hub that made an offer sent of a Unit before it: the
// offer's previous version, or else the version of the Unit copied from it,
// or else the Unit as it is.
func lastSent(c cubclient.Client, read reader, space, unit, toSpace, toUnit string, offered []byte) (map[string]string, error) {
	revs, err := rows(c, "revision", "list", unit, "--space", space)
	if err != nil {
		return nil, err
	}
	for _, r := range revs {
		rev := object(r, "Revision")
		if rev == nil {
			rev = r
		}
		values, data, err := read("revision", "data", unit, fmt.Sprint(cubclient.Number(rev, "RevisionNum")), "--space", space)
		if err != nil {
			continue
		}
		if len(bytes.TrimSpace(data)) > 0 && !bytes.Equal(bytes.TrimSpace(data), bytes.TrimSpace(offered)) {
			return values, nil
		}
	}
	if revs, err = rows(c, "revision", "list", toUnit, "--space", toSpace); err != nil {
		return nil, err
	}
	for _, r := range revs {
		rev := object(r, "Revision")
		if rev == nil {
			rev = r
		}
		d := cubclient.String(rev, "Description")
		if strings.HasPrefix(d, "Copied from ") || strings.HasPrefix(d, "Later version from ") {
			values, _, err := read("revision", "data", toUnit, fmt.Sprint(cubclient.Number(rev, "RevisionNum")), "--space", toSpace)
			return values, err
		}
	}
	values, _, err := read("unit", "data", toUnit, "--space", toSpace)
	return values, err
}
