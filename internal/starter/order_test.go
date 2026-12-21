package starter

import (
	"errors"
	"strings"
	"testing"
)

// vercelAfter is the shipped Vercel starter with after: [web], as a team
// whose Vercel apps are also small web services would write it.
func vercelAfter(t *testing.T, after string) *Manifest {
	t.Helper()
	v := byName(shipped(t), "vercel")
	text := strings.Replace(string(v.Raw), "wires:", "after: ["+after+"]\nwires:", 1)
	m, err := Parse("vercel.yaml", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func refusedAs(err error) []Refusal {
	var r *Refused
	if !errors.As(err, &r) {
		return nil
	}
	var out []Refusal
	for _, p := range r.Problems {
		out = append(out, p.Refusal)
	}
	return out
}

// An app the web starter and the Vercel starter both fit takes both, in
// the order the Vercel file declares: web's defaults beneath, Vercel's on
// top, each credited to its own starter.
func TestTwoStartersConnectOneAppInTheOrderTheFileDeclares(t *testing.T) {
	web := byName(shipped(t), "web")
	v := vercelAfter(t, "web")
	p, err := Make([]Match{{Starter: web, Matched: true}, {Starter: v, Matched: true}}, Already{"PORT": {{Key: "PORT", Value: "3000", By: "you, in .env"}}})
	if err != nil || p == nil || p.Starter != v || p.Under == nil || p.Under.Starter != web {
		t.Fatalf("plan %+v, %v", p, err)
	}
	if got := p.OrderText(); got != "web@1 then vercel@1" {
		t.Fatalf("order %q", got)
	}
	for _, d := range p.Under.Set {
		if d.Key == "PORT" {
			t.Fatal("web sets PORT, which the person set")
		}
	}
	var said strings.Builder
	p.Report("shop", &said)
	if !strings.Contains(said.String(), "Order: web (version 1, web.yaml), then vercel") {
		t.Fatalf("the plan does not say the order:\n%s", said.String())
	}
	// Seen to fail: with the order not read, the app takes the Vercel
	// starter alone, and web's defaults are not beneath it.
	plant("no-after", func() {
		p, _ = Make([]Match{{Starter: web, Matched: true}, {Starter: v, Matched: true}}, nil)
	})
	if p == nil || p.Under != nil {
		t.Fatalf("with the order not read, web is still beneath: %+v", p)
	}
}

// Each way an order can be wrong is refused by its own name, and with the
// one check that refuses it planted out, it is not.
func TestAWrongOrderIsRefusedByName(t *testing.T) {
	web := byName(shipped(t), "web")
	cases := []struct {
		name    string
		refusal Refusal
		fault   string
		matches func() []Match
	}{
		{"after a starter neither the hub nor the folder holds", AfterUnknown, "after-unknown", func() []Match {
			return []Match{{Starter: web, Matched: true}, {Starter: vercelAfter(t, "edge-web"), Matched: true}}
		}},
		{"two starters each after the other", AfterCycle, "cycle", func() []Match {
			w := *web
			w.After = []string{"vercel"}
			v := vercelAfter(t, "web")
			v.LooksFor.Provider = ""
			return []Match{{Starter: &w, Matched: true}, {Starter: v, Matched: true}}
		}},
		{"after a starter that claims one of its keys", TwoStarters, "overlap", func() []Match {
			w := *web
			w.Owns = append(append([]string{}, web.Owns...), "EDGE_")
			return []Match{{Starter: &w, Matched: true}, {Starter: vercelAfter(t, "web"), Matched: true}}
		}},
	}
	for _, c := range cases {
		_, err := Make(c.matches(), nil)
		got := refusedAs(err)
		if len(got) == 0 || got[0] != c.refusal {
			t.Errorf("%s: refused as %v, not %s", c.name, got, c.refusal)
		}
		var after []Refusal
		plant(c.fault, func() { _, e := Make(c.matches(), nil); after = refusedAs(e) })
		for _, r := range after {
			if r == c.refusal {
				t.Errorf("%s: still refused as %s with %s planted", c.name, c.refusal, c.fault)
			}
		}
	}
	if _, err := Parse("self.yaml", []byte(strings.Replace(string(web.Raw), "wires:", "after: [web]\nwires:", 1))); !errors.As(err, new(*Refused)) || refusedAs(err)[0] != AfterCycle {
		t.Errorf("a starter after itself: %v", err)
	}
}
