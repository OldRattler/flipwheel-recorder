package main

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// The numbers behind the Best Trades list. For every version of every item it estimates a fair price, how unsure
// that price is, and how fast it sells. Thin evidence is pulled toward what similar items do (empirical Bayes),
// because picking the best-looking of thousands of raw estimates mostly picks the luckiest mistakes.

type estimate struct {
	fair  float64 // cautious fair price, copper
	alpha float64 // sales seen, as a gamma distribution: shape...
	beta  float64 // ...and rate in days. Mean sales a day = alpha / beta
}

const (
	// Of the auctions that vanish early, the share that were sales. Measured on US RP-PvP Horde, December 27, 2026:
	// auctions that weren't the cheapest vanished about a fifth (suffix gear) to a third (other) as often as the
	// cheapest, and those are mostly cancellations.
	realSuffix, realPlain, realGoods = 0.8, 0.7, 0.5
	priorShape                       = 0.5  // sales rates differ widely between items
	defaultRate                      = 0.35 // a day, until there are sales counts
	eveningShare                     = 0.6  // what an average hour sells against an evening hour, until a full day is covered
)

// exposure is how many days the sales counts cover.
func (m *Market) exposure() float64 {
	var h int32
	for i, t := range m.Hours {
		gap := int32(1)
		if i > 0 {
			gap = t - m.Hours[i-1]
		}
		h += min(gap, 12)
	}
	return float64(h) / 24
}

// suffixModel fits log price = item + suffix over all suffix gear, so a version with little data of its own gets
// the usual price of its item, moved up or down by what its suffix is worth across the whole market.
func suffixModel(price map[string]float64) func(id, suffix string) (float64, bool) {
	type obs struct {
		id, s string
		y, w  float64
	}
	var data []obs
	for key, p := range price {
		if id, s, _ := strings.Cut(key, ":"); s != "" {
			data = append(data, obs{id, s, math.Log(p), 1})
		}
	}
	sort.Slice(data, func(i, j int) bool { return data[i].id+data[i].s < data[j].id+data[j].s })
	item, suffix := map[string]float64{}, map[string]float64{}
	mean := 0.0
	for _, o := range data {
		mean += o.y / float64(len(data))
	}
	type sum struct{ y, w float64 }
	for round := 0; round < 25; round++ {
		bi, bs := map[string]sum{}, map[string]sum{}
		for _, o := range data {
			s := bi[o.id]
			bi[o.id] = sum{s.y + o.w*(o.y-mean-suffix[o.s]), s.w + o.w}
		}
		for id, s := range bi {
			item[id] = s.y / (s.w + 0.1)
		}
		for _, o := range data {
			s := bs[o.s]
			bs[o.s] = sum{s.y + o.w*(o.y-mean-item[o.id]), s.w + o.w}
		}
		for name, s := range bs {
			suffix[name] = s.y / (s.w + 5)
		}
		// absurd prices count for less
		miss := make([]float64, len(data))
		for i, o := range data {
			miss[i] = math.Abs(o.y - mean - item[o.id] - suffix[o.s])
		}
		sorted := append([]float64(nil), miss...)
		sort.Float64s(sorted)
		limit := 1e-6
		if len(sorted) > 0 {
			limit += 1.5 * 1.48 * sorted[len(sorted)/2]
		}
		for i := range data {
			data[i].w = math.Min(1, limit/(miss[i]+1e-9))
		}
	}
	return func(id, s string) (float64, bool) {
		i, ok := item[id]
		return mean + i + suffix[s], ok
	}
}

func (m *Market) estimates() map[string]estimate {
	today := int32(m.Time / 86400)
	goods := map[string]bool{}
	for _, l := range m.Listings {
		if l.Goods {
			goods[l.Key] = true
		}
	}
	usual := map[string]float64{}
	for key, it := range m.Items {
		if len(it.Lows) > 0 {
			usual[key] = float64(max(it.usual(), 1))
		}
	}
	model := suffixModel(usual)
	days := m.exposure()
	daytime := eveningShare + (1-eveningShare)*math.Min(1, days)
	// sales per item, with one-day bursts damped: a pile vanishing at once is often one seller or one buyer
	sales := func(key string, it *Item) float64 {
		var k float64
		for _, d := range it.Days {
			if d.Day > today-7 && d.Sold > 0 {
				s := float64(d.Sold)
				if !goods[key] {
					s = math.Min(s, 1+2*math.Sqrt(s))
				}
				k += s
			}
		}
		switch {
		case goods[key]:
			return k * realGoods
		case !strings.HasSuffix(key, ":"):
			return k * realSuffix
		}
		return k * realPlain
	}
	class := func(key string) int {
		if goods[key] {
			return 2
		} else if strings.HasSuffix(key, ":") {
			return 1
		}
		return 0
	}
	var total, count [3]float64
	for key := range usual {
		c := class(key)
		total[c] += sales(key, m.Items[key])
		count[c]++
	}
	rate := [3]float64{defaultRate, defaultRate, defaultRate}
	if days >= 1.0/12 {
		for c := range rate {
			// worth 200 items of the default, so a small class can't run wild
			rate[c] = (total[c]*daytime + defaultRate*200*days) / ((count[c] + 200) * days)
			rate[c] = math.Max(rate[c], 0.02)
		}
	}
	out := make(map[string]estimate, len(usual))
	for key, ask := range usual {
		it := m.Items[key]
		id, suffix, _ := strings.Cut(key, ":")
		k := sales(key, it)
		week := it.over(today, 7, 0)
		readings := 0.0
		for _, d := range it.Days {
			if d.N > 0 && d.Day > today-14 {
				readings++
			}
		}
		// its own price: what is asked, and with double weight what was paid
		seen := math.Min(readings, 10) / 2
		paid := 2 * math.Min(k, 20)
		own := math.Log(ask)
		if week.sold > 0 {
			own = (seen*own + paid*math.Log(math.Max(1, float64(week.value)/float64(week.sold)))) / (seen + paid)
		}
		evidence := seen + paid
		noise := 0.35 * 0.35 / (1 + evidence)
		y := own
		variance := noise + 0.01
		if fit, ok := model(id, suffix); suffix != "" && ok {
			// How far to trust the fit, checked against what other sellers asked 3 hours later (1,139 versions): even a
			// single reading of a version's own price says more. Where a version was listed far under the fit, later
			// listings came in at about 0.37 of it, so a low price is mostly real and only partly a mistake.
			w := evidence / (evidence + 0.17)
			y = w*own + (1-w)*fit
			variance = w*w*noise + (1-w)*(1-w)*0.25 + 0.01 // the fit misses by about 50% on unseen versions
		}
		e := estimate{fair: math.Exp(y - math.Sqrt(variance)/2)}
		r := rate[class(key)]
		e.alpha = priorShape + k*daytime
		e.beta = priorShape/r + days
		out[key] = e
	}
	return out
}

// values is what each suffix version is worth by the other suffixes of the same item. Only items seen with 3 or more.
func (m *Market) values() map[string]float64 {
	usual, versions := map[string]float64{}, map[string]int{}
	for key, it := range m.Items {
		id, suffix, _ := strings.Cut(key, ":")
		if suffix != "" && len(it.Lows) > 0 {
			usual[key] = float64(max(it.usual(), 1))
			versions[id]++
		}
	}
	model := suffixModel(usual)
	out := map[string]float64{}
	for key := range usual {
		id, suffix, _ := strings.Cut(key, ":")
		if versions[id] >= 3 {
			if y, ok := model(id, suffix); ok {
				out[key] = math.Exp(y)
			}
		}
	}
	return out
}

func (e estimate) lua() string {
	return strconv.Itoa(int(math.Max(1, math.Min(e.fair, 2e9)))) + "," + strconv.Itoa(int(e.alpha*100)) + "," + strconv.Itoa(max(1, int(e.beta*100)))
}
