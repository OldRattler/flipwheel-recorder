package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

//go:embed trends.html
var trendsPage string

type trendItem struct {
	ID     int        `json:"i"`
	Name   string     `json:"n"`
	Suffix string     `json:"s"`
	Low    int32      `json:"l"`
	Qty    int32      `json:"q"`
	Days   [][9]int64 `json:"d"` // day, min, average, max, sold, average sale, listed, span, imported
}

const maxTrendItems = 12000

// writeTrends saves the chart page with its data inside, so it opens without any server.
func writeTrends(c *Config, markets map[string]*Market) error {
	data := map[string]any{"region": strings.ToUpper(c.Region), "ruleset": c.Ruleset}
	houses := map[string]any{}
	for faction, m := range markets {
		var items []trendItem
		traded := map[int]int64{}
		today := int32(m.Time / 86400)
		for key, it := range m.Items {
			ids, s, _ := strings.Cut(key, ":")
			id, err := strconv.Atoi(ids)
			if err != nil || len(it.Days) == 0 {
				continue
			}
			name := m.Names[id]
			if name == "" {
				name = "Item " + ids
			}
			t := trendItem{ID: id, Name: name, Suffix: s, Low: it.Low, Qty: it.Qty}
			for _, d := range it.Days {
				row := [9]int64{int64(d.Day), d.Min, 0, d.Max, d.Sold, 0, d.Listed, int64(max(d.Span, 1)), 0}
				if d.Past {
					row[8] = 1
				}
				if d.N > 0 {
					row[2] = d.Sum / d.N
				}
				if d.Sold > 0 {
					row[5] = d.Value / d.Sold
				}
				t.Days = append(t.Days, row)
			}
			traded[id] += it.over(today, 30, 0).value
			items = append(items, t)
		}
		// whole items stay together, so every suffix can be compared; the least traded go first when there are too many
		sort.Slice(items, func(i, j int) bool {
			a, b := items[i], items[j]
			if traded[a.ID] != traded[b.ID] {
				return traded[a.ID] > traded[b.ID]
			}
			if a.ID != b.ID {
				return a.ID < b.ID
			}
			return a.Suffix < b.Suffix
		})
		if len(items) > maxTrendItems {
			items = items[:maxTrendItems]
		}
		houses[faction] = map[string]any{"time": m.Time, "hours": len(m.Hours), "items": items}
	}
	data["houses"] = houses
	b, err := json.Marshal(data) // escapes < and >, so names can't break out of the script
	if err != nil {
		return err
	}
	return writeFile(trendsPath(), []byte(strings.Replace(trendsPage, "/*DATA*/null", string(b), 1)))
}

func trendsPath() string { return filepath.Join(home(), "trends.html") }

func openTrends() error {
	if _, err := os.Stat(trendsPath()); err != nil {
		return errors.New("There are no trends yet. Run \"Update FlipWheel prices\" first.")
	}
	return openFile(trendsPath())
}
