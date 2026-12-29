package main

import (
	"bytes"
	"compress/gzip"
	"encoding/gob"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"
)

// The one-time import of prices from before recording began. It stays on this PC: Umbral Market's terms don't
// allow publishing its prices again, so it never goes to the online recorder.

const maxPast = 3000 // versions of gear to ask for one by one; the biggest price gaps between suffixes come first

var pastPause = time.Second // between requests, well under Umbral Market's limit

type PastDay struct {
	Day      int32
	Low, Qty int64
}
type Past struct {
	Days  map[string][]PastDay // by item key, oldest first
	Done  map[string]bool      // "id|bkey"
	Plain bool                 // the plain items are in
	Todo  int                  // versions that will be asked for
	Ended bool
}

func pastPath(c *Config, faction string) string {
	return filepath.Join(home(), "data", "past-"+fileName(c.Region, c.Ruleset, faction))
}

func loadPast(path string) *Past {
	p := &Past{}
	if f, err := os.Open(path); err == nil {
		defer f.Close()
		if z, err := gzip.NewReader(f); err != nil || gob.NewDecoder(z).Decode(p) != nil {
			p = &Past{} // it can simply be downloaded again
		}
	}
	if p.Days == nil {
		p.Days = map[string][]PastDay{}
	}
	if p.Done == nil {
		p.Done = map[string]bool{}
	}
	return p
}

func (p *Past) save(path string) error {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if err := gob.NewEncoder(z).Encode(p); err != nil {
		return err
	}
	z.Close()
	return writeFile(path, b.Bytes())
}

// add merges readings into an item. Several listings codes can share one suffix; the cheapest counts.
func (p *Past) add(key string, days []PastDay) {
	have := map[int32]PastDay{}
	for _, d := range append(p.Days[key], days...) {
		if d.Low <= 0 {
			continue
		}
		if o, ok := have[d.Day]; ok {
			d.Low, d.Qty = min(d.Low, o.Low), d.Qty+o.Qty
		}
		have[d.Day] = d
	}
	out := make([]PastDay, 0, len(have))
	for _, d := range have {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day < out[j].Day })
	if len(out) > 0 {
		p.Days[key] = out
	}
}

// merge puts imported days in front of the recorded ones. Recorded days always win.
func (m *Market) merge(p *Past) {
	start := int32(m.Time / 86400)
	for _, it := range m.Items {
		if len(it.Days) > 0 {
			start = min(start, it.Days[0].Day)
		}
	}
	week := int32(m.Time/3600-keepHours) / 24
	for key, days := range p.Days {
		var old []Day
		var lows []Point
		for _, d := range days {
			if d.Day >= start {
				break
			}
			old = append(old, Day{Day: d.Day, Min: d.Low, Max: d.Low, Sum: d.Low, N: 1, Qty: d.Qty, Past: true})
			if d.Day > week {
				for b := int32(0); b < 24/binHours; b++ { // weigh a day the same as a recorded one
					lows = append(lows, Point{d.Day*24/binHours + b, int32(min(d.Low, 2_000_000_000))})
				}
			}
		}
		if len(old) == 0 {
			continue
		}
		it := m.item(key)
		it.Days, it.Lows = append(old, it.Days...), append(lows, it.Lows...)
	}
}

// umbralPatient asks again after a pause when told to slow down.
func umbralPatient(path string, q url.Values, out any) error {
	for try := 0; ; try++ {
		err := umbralGet(path, q, out)
		var he *httpError
		if try < 3 && errors.As(err, &he) && he.code == 429 {
			time.Sleep(60 * pastPause)
			continue
		}
		return err
	}
}

// pastPlain gets every item without a suffix in one request.
func (p *Past) pastPlain(region string, house int) error {
	var r struct {
		Days   []float64            `json:"days"`
		Fields []string             `json:"fields"`
		Items  map[string][][]int64 `json:"items"`
	}
	if err := umbralPatient("/history", url.Values{"region": {region}, "house": {strconv.Itoa(house)}}, &r); err != nil {
		return err
	}
	low, qty := index(r.Fields, "minp"), index(r.Fields, "qty")
	if low < 0 || qty < 0 {
		return errors.New("Umbral Market changed its history format")
	}
	for id, days := range r.Items {
		var out []PastDay
		for i, d := range days {
			if i < len(r.Days) && len(d) > max(low, qty) {
				out = append(out, PastDay{int32(r.Days[i] / 86400), d[low], d[qty]})
			}
		}
		p.add(id+":", out)
	}
	p.Plain = true
	return nil
}

func (p *Past) pastVersion(region string, house int, r umbralRow) error {
	var h struct {
		Fields []string    `json:"fields"`
		Points [][]float64 `json:"points"`
	}
	err := umbralPatient("/history/"+strconv.Itoa(r.id), url.Values{"region": {region}, "house": {strconv.Itoa(house)}, "period": {"all"}, "bkey": {r.bkey}}, &h)
	var he *httpError
	if errors.As(err, &he) && he.code == 404 {
		return nil // no history for this one
	}
	if err != nil {
		return err
	}
	ts, low, qty := index(h.Fields, "ts"), index(h.Fields, "minp"), index(h.Fields, "qty")
	if ts < 0 || low < 0 || qty < 0 {
		return errors.New("Umbral Market changed its history format")
	}
	var out []PastDay
	for _, d := range h.Points {
		if len(d) > max(ts, low, qty) {
			out = append(out, PastDay{int32(d[ts] / 86400), int64(d[low]), int64(d[qty])})
		}
	}
	p.add(strconv.Itoa(r.id)+":"+r.suffix, out)
	return nil
}

func index(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

// rank puts gear whose suffixes differ most in price first, and keeps an item's versions together.
func rank(rows []umbralRow) []umbralRow {
	type span struct{ lo, hi int }
	fam := map[int]span{}
	var out []umbralRow
	for _, r := range rows {
		if r.suffix == "" || r.bkey == "" {
			continue
		}
		s, ok := fam[r.id]
		if !ok {
			s = span{r.low, r.low}
		}
		fam[r.id] = span{min(s.lo, r.low), max(s.hi, r.low)}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := fam[out[i].id], fam[out[j].id]
		if a.hi-a.lo != b.hi-b.lo {
			return a.hi-a.lo > b.hi-b.lo
		}
		if out[i].id != out[j].id {
			return out[i].id < out[j].id
		}
		return out[i].bkey < out[j].bkey
	})
	if len(out) > maxPast {
		out = out[:maxPast]
	}
	return out
}

func stopPath() string { return filepath.Join(home(), "stop") }

// importPast runs in the background and carries on where it left off if it was interrupted.
func importPast() (string, error) {
	c, err := loadConfig()
	if err != nil {
		return "", err
	}
	if !c.Past {
		return "", nil
	}
	unlock, touch, err := lockFile("import.lock")
	if err != nil {
		return "", nil // already running
	}
	defer unlock()
	os.Remove(stopPath())
	set, err := umbralFindSet(c)
	if err != nil {
		return "", err
	}
	total := 0
	for _, faction := range c.markets() {
		path, house := pastPath(c, faction), set.house(faction)
		p := loadPast(path)
		if p.Ended {
			continue
		}
		rows, _, err := umbralItems(c, set.Set, faction)
		if err != nil {
			return "", err
		}
		if !p.Plain {
			if err := p.pastPlain(c.Region, house); err != nil {
				return "", err
			}
		}
		todo := rank(rows)
		if faction == neutral && len(todo) > maxPast/3 {
			todo = todo[:maxPast/3]
		}
		p.Todo = len(todo)
		if err := p.save(path); err != nil {
			return "", err
		}
		failed := 0
		for i, r := range todo {
			id := strconv.Itoa(r.id) + "|" + r.bkey
			if p.Done[id] {
				continue
			}
			if _, err := os.Stat(stopPath()); err == nil { // Setup wants to replace this program
				return "", p.save(path)
			}
			time.Sleep(pastPause)
			if err := p.pastVersion(c.Region, house, r); err != nil {
				if failed++; failed >= 5 {
					p.save(path)
					return "", fmt.Errorf("past prices stopped for now: %w", err)
				}
				continue
			}
			failed = 0
			p.Done[id] = true
			if i%50 == 0 {
				touch()
				if err := p.save(path); err != nil {
					return "", err
				}
			}
		}
		p.Ended = true
		if err := p.save(path); err != nil {
			return "", err
		}
		total += len(p.Days)
	}
	if total == 0 {
		return "", nil
	}
	if _, err := update(); err != nil { // show the result; the next hourly update does it otherwise
		logf("after import: %v", err)
	}
	return fmt.Sprintf("Past prices imported for %d items.", total), nil
}
