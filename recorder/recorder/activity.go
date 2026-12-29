package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// When the market is busy. For every comparison of two auction lists this keeps what sold, what was newly listed and
// how high prices stood, for a few kinds of items, so the best hours and days to buy and to sell can be worked out.

const keepActivity = 400 // days

var kinds = [4]string{"suffix gear under 1g", "suffix gear 1g and up", "other gear and items", "stacked goods"}

// Slot is one kind of item between two lists. Times are Unix seconds.
type Slot struct {
	From, To int64
	Kind     int8
	Auctions int64   // auctions sold
	Units    int64   // units sold
	Value    int64   // copper paid
	Listed   int64   // new auctions
	Up       int64   // auctions up at the end
	Level    float64 // cheapest price now / its usual price, the middle one of all items; 0 = too few to say
	Items    int64   // items behind Level
}

func kindOf(l Listing) int8 {
	switch {
	case l.Goods:
		return 3
	case strings.HasSuffix(l.Key, ":"):
		return 2
	case l.Price >= 10000:
		return 1
	}
	return 0
}

type activity [4]Slot

func (a *activity) sold(l Listing, qty int32) {
	s := &a[kindOf(l)]
	s.Auctions, s.Units, s.Value = s.Auctions+1, s.Units+int64(qty), s.Value+int64(qty)*l.Price
}

// finish is called while the items still hold the prices from before this list.
func (m *Market) finish(a *activity, prev, now map[int64]Listing, from, to int64) {
	low := map[string]Listing{}
	for id, l := range now {
		s := &a[kindOf(l)]
		s.Up++
		if _, old := prev[id]; !old {
			s.Listed++
		}
		if c, ok := low[l.Key]; !ok || l.Price < c.Price {
			low[l.Key] = l
		}
	}
	var levels [4][]float64
	for key, l := range low {
		if it := m.Items[key]; it != nil && len(it.Lows) >= 4 { // half a day of prices
			k := kindOf(Listing{Key: key, Goods: l.Goods, Price: int64(it.usual())})
			levels[k] = append(levels[k], float64(l.Price)/math.Max(1, float64(it.usual())))
		}
	}
	for k := range a {
		s := a[k]
		s.Kind, s.From, s.To, s.Items = int8(k), from, to, int64(len(levels[k]))
		if n := len(levels[k]); n >= 30 {
			sort.Float64s(levels[k])
			s.Level = levels[k][n/2]
		}
		m.Activity = append(m.Activity, s)
	}
	for len(m.Activity) > 0 && m.Activity[0].To < to-keepActivity*86400 {
		m.Activity = m.Activity[1:]
	}
}

// activityText is the part of the shared log that shows the market by hour, in this computer's time.
func activityText(house string, m *Market) string {
	var b strings.Builder
	for _, s := range m.Activity {
		fmt.Fprintf(&b, "%s;%s;%d;%d;%s;%d;%d;%d;%d;%d;%.3f\n", house, kinds[s.Kind], s.From, s.To, localTime(s.To),
			s.Auctions, s.Units, s.Value, s.Listed, s.Up, s.Level)
	}
	return b.String()
}

func localTime(at int64) string { return time.Unix(at, 0).Format("Mon 2006-01-02 15:04") }
