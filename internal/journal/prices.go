package journal

import (
	"encoding/json"
	"fmt"
	"os"
)

// Prices are dollars per million tokens, by model, from a file the person
// keeps. None are built in, and none are fetched: what a token costs is the
// person's to say, and the figure is about.
type Prices map[string]struct {
	In         float64 `json:"in"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Out        float64 `json:"out"`
}

// ReadPrices reads a file of prices; none when the path is empty.
func ReadPrices(path string) (Prices, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p Prices
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s: %v; it is JSON, dollars per million tokens by model: {\"MODEL\": {\"in\": 5, \"cacheRead\": 0.5, \"cacheWrite\": 6.25, \"out\": 25}}", path, err)
	}
	for m, v := range p {
		if v.In < 0 || v.CacheRead < 0 || v.CacheWrite < 0 || v.Out < 0 {
			return nil, fmt.Errorf("%s: a price for %s is below zero", path, m)
		}
	}
	return p, nil
}

// Of prices a turn, when each of its parts used one model the file prices. A
// subagent's tokens kept in a hub are not split by the cache, so they are
// priced at the uncached rate, which is the most they can have cost.
func (p Prices) Of(c TurnCost) (float64, bool) { return p.of(c.Usage) }

func (p Prices) of(u Usage) (float64, bool) {
	price := func(u Usage) (float64, bool) {
		if u.Calls == 0 {
			return 0, true
		}
		if len(u.Models) != 1 {
			return 0, false
		}
		r, ok := p[u.Models[0]]
		if !ok {
			return 0, false
		}
		return (float64(u.Input)*r.In + float64(u.CacheRead)*r.CacheRead + float64(u.CacheWrite)*r.CacheWrite + float64(u.Output)*r.Out) / 1e6, true
	}
	d, ok := price(u)
	if u.Sub != nil {
		s, ok2 := price(*u.Sub)
		d, ok = d+s, ok && ok2
	}
	return d, ok
}
