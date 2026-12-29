package main

import (
	"bytes"
	"compress/gzip"
	"encoding/gob"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	keepHours = 7 * 24
	binHours  = 3         // one lowest-price sample per item every 3 hours is plenty for a weekly median
	maxGap    = 12 * 3600 // seconds; lists further apart than this say too little about what sold
	keepDaily = 180       // days kept one by one; older ones are merged into weeks
	keepDays  = 3 * 365
)

type Point struct{ Bin, Low int32 }

// Day is one UTC day of one item, or one week (Span 7) once it is old. Prices are of the cheapest listing.
type Day struct {
	Day                 int32
	Sold, Value, Listed int64
	Min, Max, Sum       int64
	N                   int64 // readings in Sum
	Qty                 int64 // units listed at the last reading
	Span                int32
	Past                bool // imported price; sales weren't counted yet
}
type Item struct {
	Lows []Point
	Days []Day
	Qty  int32
	Low  int32
	Seen int32 // hour last listed
}
type Listing struct {
	Key    string
	Price  int64
	Qty    int32
	Bucket int8 // 0 under 30 min, 1 under 2 h, 2 under 12 h, 3 longer
	Goods  bool
}

// Market is everything remembered about one auction house.
type Market struct {
	Items    map[string]*Item // "itemID:ending"
	Bonus    map[int]string   // Blizzard bonus id -> ending
	Names    map[int]string   // item id -> plain name
	Listings map[int64]Listing
	ListHour int32 // written by version 1.0
	ListTime int64
	House    int
	Hours    []int32 // hours with a sales comparison
	Time     int64   // time of the newest prices
	UmbralAt int64   // when Umbral Market was last asked
	Demand   map[Cell]Count
	Sales    []Sale
	Activity []Slot // sales, new auctions and price level from hour to hour
}

func marketPath(c *Config, faction string) string {
	return filepath.Join(home(), "data", c.Region+"-"+c.Ruleset+"-"+faction+".bin")
}

func decodeMarket(r io.Reader) (*Market, error) {
	m := &Market{}
	z, err := gzip.NewReader(r)
	if err == nil {
		err = gob.NewDecoder(z).Decode(m)
	}
	if err != nil {
		return nil, err
	}
	m.fill()
	return m, nil
}

func (m *Market) fill() {
	if m.Items == nil {
		m.Items = map[string]*Item{}
	}
	if m.Bonus == nil {
		m.Bonus = map[int]string{}
	}
	if m.Names == nil {
		m.Names = map[int]string{}
	}
	if m.ListTime == 0 {
		m.ListTime = int64(m.ListHour) * 3600
	}
}

// loadMarket starts empty when there is no file yet. A file that can't be read is an error, never a fresh start,
// so a bad read can't wipe months of history.
func loadMarket(path string) (*Market, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		m := &Market{}
		m.fill()
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	m, err := decodeMarket(f)
	if err != nil {
		return nil, fmt.Errorf("the saved history %s can't be read: %w", filepath.Base(path), err)
	}
	return m, nil
}

func (m *Market) save(path string) error {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if err := gob.NewEncoder(z).Encode(m); err != nil {
		return err
	}
	z.Close()
	return writeFile(path, b.Bytes())
}

func (m *Market) item(key string) *Item {
	it := m.Items[key]
	if it == nil {
		it = &Item{}
		m.Items[key] = it
	}
	return it
}

func (it *Item) day(day int32) *Day {
	if n := len(it.Days); n == 0 || it.Days[n-1].Day+max(it.Days[n-1].Span, 1) <= day {
		it.Days = append(it.Days, Day{Day: day})
	}
	return &it.Days[len(it.Days)-1]
}

// compact merges days older than keepDaily into weeks and drops what is older than keepDays.
func compact(days []Day, today int32) []Day {
	if len(days) == 0 || days[0].Day > today-keepDaily-7 && days[0].Span < 7 {
		return days
	}
	out := days[:0:0]
	for _, d := range days {
		week := d.Day - d.Day%7
		if d.Day <= today-keepDays {
			continue
		}
		if d.Span == 7 || week+7 > today-keepDaily {
			out = append(out, d)
			continue
		}
		if n := len(out); n > 0 && out[n-1].Span == 7 && out[n-1].Day == week {
			w := &out[n-1]
			if d.N > 0 && (w.N == 0 || d.Min < w.Min) {
				w.Min = d.Min
			}
			w.Max = max(w.Max, d.Max)
			w.Sold, w.Value, w.Listed = w.Sold+d.Sold, w.Value+d.Value, w.Listed+d.Listed
			w.Sum, w.N, w.Qty = w.Sum+d.Sum, w.N+d.N, d.Qty
			continue
		}
		d.Day, d.Span = week, 7
		out = append(out, d)
	}
	return out
}

type quote struct {
	low int64
	qty int64
}

// addPrices records one reading of the house: lowest price and amount per item.
func (m *Market) addPrices(q map[string]quote, at int64) {
	hour := int32(at / 3600)
	bin := hour / binHours
	for _, it := range m.Items {
		it.Qty, it.Low = 0, 0
	}
	for key, v := range q {
		it := m.item(key)
		low := int32(min(v.low, 2_000_000_000))
		it.Low, it.Qty, it.Seen = low, int32(min(v.qty, 2_000_000_000)), hour
		if n := len(it.Lows); n == 0 || it.Lows[n-1].Bin < bin {
			it.Lows = append(it.Lows, Point{bin, low})
		}
		d := it.day(hour / 24)
		if d.N == 0 || v.low < d.Min {
			d.Min = v.low
		}
		d.Max = max(d.Max, v.low)
		d.Sum, d.N, d.Qty = d.Sum+v.low, d.N+1, v.qty
	}
	m.Time = max(m.Time, at)
	oldest, day := (hour-keepHours)/binHours, hour/24
	for key, it := range m.Items {
		for len(it.Lows) > 0 && it.Lows[0].Bin < oldest {
			it.Lows = it.Lows[1:]
		}
		it.Days = compact(it.Days, day)
		if len(it.Lows) == 0 && len(it.Days) == 0 {
			delete(m.Items, key)
		}
	}
}

func (m *Market) learnSuffixes(rows []umbralRow) {
	for _, r := range rows {
		if id, err := strconv.Atoi(r.bkey); err == nil && r.suffix != "" {
			m.Bonus[id] = r.suffix
		}
		if r.name != "" {
			name := r.name
			if n := len(name) - len(r.suffix); r.suffix != "" && n > 0 && strings.EqualFold(name[n:], r.suffix) {
				name = strings.TrimSpace(name[:n])
			}
			m.Names[r.id] = name
		}
	}
}

// The least time a listing has left, by bucket, in seconds.
var leastLeft = [4]int64{0, 1800, 2 * 3600, 12 * 3600}

var buckets = map[string]int8{"SHORT": 0, "MEDIUM": 1, "LONG": 2, "VERY_LONG": 3}

// snapshot turns Blizzard's listings into priced ones. Gear whose ending has no known name is left out,
// because pricing it as the plain item would be wrong.
func (m *Market) snapshot(list []auction) map[int64]Listing {
	out := make(map[int64]Listing, len(list))
	for _, a := range list {
		qty := max(a.Quantity, 1)
		l := Listing{Qty: int32(qty), Bucket: 2}
		if a.UnitPrice > 0 {
			l.Price, l.Goods = a.UnitPrice, true
		} else if a.Buyout > 0 {
			l.Price = a.Buyout / int64(qty)
		} else {
			continue // bid only
		}
		if b, ok := buckets[a.TimeLeft]; ok {
			l.Bucket = b
		}
		suffix := ""
		if len(a.Item.Bonus) > 0 {
			for _, id := range a.Item.Bonus {
				if s := m.Bonus[id]; s != "" {
					suffix = s
				}
			}
			if suffix == "" {
				continue
			}
		}
		l.Key = strconv.Itoa(a.Item.ID) + ":" + suffix
		out[a.ID] = l
	}
	return out
}

// addSales compares two lists. Listings keep their id for life, so one that disappears early was bought
// or canceled. It counts as sold only when nothing suggests a cancel, so the counts are estimates.
func (m *Market) addSales(now map[int64]Listing, at int64) {
	hour := int32(at / 3600)
	prev, gap := m.Listings, at-m.ListTime
	if len(prev) > 0 && gap <= 0 {
		return
	}
	// a list that suddenly lost half its auctions is a broken download or a wipe, not a buying spree
	usable := len(prev) > 0 && gap <= maxGap && (len(prev) < 200 || len(now) > len(prev)/2)
	day := func(key string) *Day { return m.item(key).day(hour / 24) }
	newLow, keptLow := map[string]int64{}, map[string]int64{}
	for id, l := range now {
		_, old := prev[id]
		low := newLow
		if old {
			low = keptLow
		}
		if p, ok := low[l.Key]; !ok || l.Price < p {
			low[l.Key] = l.Price
		}
		if !old {
			day(l.Key).Listed += int64(l.Qty)
		}
	}
	if usable {
		prices := map[string][]int64{}
		for _, l := range prev {
			prices[l.Key] = append(prices[l.Key], l.Price)
		}
		for _, p := range prices {
			sort.Slice(p, func(i, j int) bool { return p[i] < p[j] })
		}
		var busy activity
		gone := map[int64]bool{}
		sell := func(l Listing, qty int32) {
			d := day(l.Key)
			d.Sold += int64(qty)
			d.Value += int64(qty) * l.Price
			busy.sold(l, qty)
		}
		for id, l := range prev {
			if cur, ok := now[id]; ok {
				if l.Goods && cur.Qty < l.Qty {
					sell(l, l.Qty-cur.Qty)
				}
				continue
			}
			p := prices[l.Key]
			switch {
			case leastLeft[l.Bucket] < gap: // may simply have run out
			case l.Price > 3*p[len(p)/2]: // nobody pays 3x the going rate
			case l.Goods:
				// buyers take the cheapest first
				if low, ok := keptLow[l.Key]; !ok || l.Price <= low {
					sell(l, l.Qty)
				}
			default:
				// a listing of the same thing appearing for less looks like a relist
				if low, ok := newLow[l.Key]; !ok || l.Price <= low {
					sell(l, l.Qty)
					gone[id] = true
				}
			}
		}
		m.demand(prev, gone, m.ListTime, at)
		m.finish(&busy, prev, now, m.ListTime, at)
		if n := len(m.Hours); n == 0 || m.Hours[n-1] != hour {
			m.Hours = append(m.Hours, hour)
		}
	}
	for len(m.Hours) > 0 && m.Hours[0] <= hour-keepHours {
		m.Hours = m.Hours[1:]
	}
	m.Listings, m.ListHour, m.ListTime = now, hour, at
}

func quotes(list map[int64]Listing) map[string]quote {
	q := map[string]quote{}
	for _, l := range list {
		v, ok := q[l.Key]
		if !ok || l.Price < v.low {
			v.low = l.Price
		}
		v.qty += int64(l.Qty)
		q[l.Key] = v
	}
	return q
}

func umbralQuotes(rows []umbralRow) map[string]quote {
	q := map[string]quote{}
	for _, r := range rows {
		if r.suffix == "" && r.bkey != "" {
			continue // a version we can't name
		}
		key := strconv.Itoa(r.id) + ":" + r.suffix
		v, ok := q[key]
		if !ok || int64(r.low) < v.low {
			v.low = int64(r.low)
		}
		v.qty += int64(r.qty)
		q[key] = v
	}
	return q
}

// usual is the typical lowest price: the middle of the week's readings. One mispriced listing can't move it.
func (it *Item) usual() int32 {
	p := make([]int32, len(it.Lows))
	for i, v := range it.Lows {
		p[i] = v.Low
	}
	sort.Slice(p, func(i, j int) bool { return p[i] < p[j] })
	return p[(len(p)-1)/2]
}

type totals struct{ sold, value, listed, low, days int64 }

// over adds up the days in (today-from, today-to].
func (it *Item) over(today, from, to int32) (t totals) {
	var sum, n int64
	for _, d := range it.Days {
		if d.Day > today-from && d.Day <= today-to {
			t.sold, t.value, t.listed = t.sold+d.Sold, t.value+d.Value, t.listed+d.Listed
			if d.N > 0 {
				sum, n = sum+d.Sum/d.N, n+1
			}
		}
	}
	if n > 0 {
		t.low, t.days = sum/n, n
	}
	return
}

const noTrend = 9999

// trend is the change of this week's average price against the week before, in percent.
func (it *Item) trend(today int32) int64 {
	now, before := it.over(today, 7, 0), it.over(today, 14, 7)
	if now.days < 3 || before.days < 3 || before.low == 0 {
		return noTrend
	}
	return max(-99, min((now.low-before.low)*100/before.low, 999))
}

// lua writes one faction's prices in the form the addon reads.
func (m *Market) lua(c *Config, faction string) (string, int) {
	type row struct {
		id int
		s  string
		it *Item
	}
	var rows []row
	index := map[string]int{"": 0}
	var suffixes []string
	for key, it := range m.Items {
		id, s, _ := strings.Cut(key, ":")
		n, err := strconv.Atoi(id)
		if err != nil || len(it.Lows) == 0 {
			continue
		}
		rows = append(rows, row{n, s, it})
		if _, ok := index[s]; !ok {
			index[s] = 1
			suffixes = append(suffixes, s)
		}
	}
	sort.Strings(suffixes)
	for i, s := range suffixes {
		index[s] = i + 1
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].id != rows[j].id {
			return rows[i].id < rows[j].id
		}
		return rows[i].s < rows[j].s
	})
	var b strings.Builder
	fmt.Fprintf(&b, "FlipWheel_Data[%q] = { time = %d, sales = %t, hours = %d, region = %q, ruleset = %q,\nsuffixes = {",
		faction, m.Time, len(m.Hours) > 0, len(m.Hours), c.Region, c.Ruleset)
	for _, s := range suffixes {
		fmt.Fprintf(&b, "%q,", s)
	}
	b.WriteString("},\nrows = [[\n")
	today := int32(m.Time / 86400)
	est, worth := m.estimates(), m.values()
	for _, r := range rows {
		w, month := r.it.over(today, 7, 0), r.it.over(today, 30, 0)
		var avg int64
		if w.sold > 0 {
			avg = w.value / w.sold
		}
		fmt.Fprintf(&b, "%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%s,%s\n", r.id, index[r.s], r.it.Low, r.it.usual(), avg, w.sold, w.listed, r.it.Qty,
			month.low, month.sold, r.it.trend(today), est[strconv.Itoa(r.id)+":"+r.s].lua(), whole(worth[strconv.Itoa(r.id)+":"+r.s]))
	}
	b.WriteString("]] }\n")
	return b.String(), len(rows)
}

func lock() (func(), error) {
	unlock, _, err := lockFile("update.lock")
	return unlock, err
}

// lockFile keeps two copies from doing the same job. touch shows that a long job is still alive.
func lockFile(name string) (unlock, touch func(), err error) {
	path := filepath.Join(home(), name)
	if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) > 15*time.Minute {
		os.Remove(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("another update is already running. Try again in a minute")
	}
	f.Close()
	return func() { os.Remove(path) }, func() { now := time.Now(); os.Chtimes(path, now, now) }, nil
}
