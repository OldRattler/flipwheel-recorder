package main

import (
	"fmt"
	"sort"
	"strings"
)

// What buyers of suffix gear really pay. For every comparison of two auction lists this counts how long listings were up
// at a price and how many sold, by suffix, competition and price against the usual worth. That gives the chance to sell
// at any price without guessing.

const (
	keepSales  = 21 // days
	keepDemand = 26 // weeks
)

// Cell is one kind of listing. Ratio is the place in ratioEdges of price / worth.
type Cell struct {
	Week   int32
	Suffix string
	Dear   bool // worth 1 gold or more
	Place  int8 // 0 the only one of its version, 1 the cheapest of several, 2 not the cheapest
	Ratio  int8
}
type Count struct {
	Hours float64 // listings x hours up
	Sold  int64
	Value int64
}

// Sale is one suffix auction that sold, as far as can be told from outside.
type Sale struct {
	At    int64
	Key   string
	Price int64
	Worth int64
	Place int8
}

var ratioEdges = [...]float64{0.5, 0.8, 1.25, 2, 3, 4, 6, 10}

func (m *Market) demand(prev map[int64]Listing, gone map[int64]bool, from, to int64) {
	if m.Demand == nil {
		m.Demand = map[Cell]Count{}
	}
	worth := m.values()
	type first struct {
		id    int64
		price int64
		n     int
	}
	best := map[string]first{}
	for id, l := range prev {
		if l.Goods || strings.HasSuffix(l.Key, ":") {
			continue
		}
		b, ok := best[l.Key]
		if !ok || l.Price < b.price || l.Price == b.price && id < b.id {
			b.id, b.price = id, l.Price
		}
		b.n++
		best[l.Key] = b
	}
	hours := float64(to-from) / 3600
	week := int32(to / 86400 / 7)
	for id, l := range prev {
		w := worth[l.Key]
		if w <= 0 || l.Goods || leastLeft[l.Bucket] < to-from {
			continue // it could have run out
		}
		c := Cell{Week: week, Suffix: l.Key[strings.IndexByte(l.Key, ':')+1:], Dear: w >= 10000}
		if b := best[l.Key]; b.id != id {
			c.Place = 2
		} else if b.n > 1 {
			c.Place = 1
		}
		for c.Ratio < int8(len(ratioEdges)) && float64(l.Price)/w >= ratioEdges[c.Ratio] {
			c.Ratio++
		}
		n := m.Demand[c]
		n.Hours += hours
		if gone[id] {
			n.Sold++
			n.Value += l.Price
			m.Sales = append(m.Sales, Sale{to, l.Key, l.Price, int64(w), c.Place})
		}
		m.Demand[c] = n
	}
	for c := range m.Demand {
		if c.Week <= week-keepDemand {
			delete(m.Demand, c)
		}
	}
	for len(m.Sales) > 0 && m.Sales[0].At < to-keepSales*86400 {
		m.Sales = m.Sales[1:]
	}
}

func whole(v float64) string {
	if v < 1 {
		return ""
	}
	return fmt.Sprintf("%.0f", min(v, 2e9))
}

// demandText is the part of the shared log about prices buyers paid. items limits the list of single sales below 1 gold.
func demandText(house string, m *Market, items map[string]int64) string {
	var b strings.Builder
	cells := make([]Cell, 0, len(m.Demand))
	for c := range m.Demand {
		cells = append(cells, c)
	}
	sort.Slice(cells, func(i, j int) bool {
		x, y := cells[i], cells[j]
		if x.Week != y.Week {
			return x.Week < y.Week
		}
		if x.Suffix != y.Suffix {
			return x.Suffix < y.Suffix
		}
		if x.Dear != y.Dear {
			return y.Dear
		}
		if x.Place != y.Place {
			return x.Place < y.Place
		}
		return x.Ratio < y.Ratio
	})
	for _, c := range cells {
		n := m.Demand[c]
		fmt.Fprintf(&b, "demand;%s;%d;%s;%t;%d;%d;%.1f;%d;%d\n", house, c.Week, c.Suffix, c.Dear, c.Place, c.Ratio, n.Hours, n.Sold, n.Value)
	}
	for _, s := range m.Sales {
		if _, ok := items[s.Key]; ok || s.Price >= 10000 {
			fmt.Fprintf(&b, "sale;%s;%d;%s;%s;%d;%d;%d\n", house, s.At, localTime(s.At), s.Key, s.Price, s.Worth, s.Place)
		}
	}
	return b.String()
}
