package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)

// cleanRepo accepts "name/repository" or the address of its page.
func cleanRepo(s string) (string, error) {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://", "http://", "www.", "github.com/"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimSuffix(strings.Trim(s, "/"), ".git")
	if p := strings.Split(s, "/"); len(p) > 2 {
		s = p[0] + "/" + p[1]
	}
	if s != "" && !repoName.MatchString(s) {
		return "", fmt.Errorf("%q isn't a GitHub repository", s)
	}
	return s, nil
}

func fileName(region, ruleset, faction string) string {
	return region + "-" + ruleset + "-" + faction + ".bin"
}

// readHouse adds Blizzard's current list to the market. changed is false when it is the list we already have.
func readHouse(z *blizzard, m *Market, ruleset string) (changed bool, err error) {
	list, at, err := z.house(rulesetIDs[ruleset], m.House)
	if err != nil {
		return false, err
	}
	if at.Unix() <= m.ListTime {
		return false, nil
	}
	snap := m.snapshot(list)
	goods := func(l map[int64]Listing) (n int) {
		for _, v := range l {
			if v.Goods {
				n++
			}
		}
		return
	}
	if len(snap) == 0 || goods(snap) == 0 && goods(m.Listings) > 20 {
		return false, errors.New("Blizzard sent an incomplete auction list")
	}
	m.addSales(snap, at.Unix())
	if at.Unix() > m.Time {
		m.addPrices(quotes(snap), at.Unix())
	}
	return true, nil
}

// fromRecorder downloads what the online recorder has saved, and keeps a copy for when it can't be reached.
func fromRecorder(c *Config, faction string) (m *Market, warn error) {
	name := fileName(c.Region, c.Ruleset, faction)
	cache := filepath.Join(home(), "data", "online-"+name)
	req, err := http.NewRequest("GET", env("FW_RAW", "https://raw.githubusercontent.com")+"/"+c.Repo+"/data/"+name, nil)
	if err != nil {
		return nil, err
	}
	b, _, err := do(req)
	if err == nil {
		if m, err = decodeMarket(strings.NewReader(string(b))); err == nil {
			if err := writeFile(cache, b); err != nil {
				return m, err
			}
			if age := time.Since(time.Unix(m.Time, 0)); age > 6*time.Hour {
				warn = fmt.Errorf("the online recorder last saved %d hours ago. Check the Actions tab of github.com/%s", int(age.Hours()), c.Repo)
			}
			return m, warn
		}
	}
	var he *httpError
	if errors.As(err, &he) && he.code == 404 {
		err = fmt.Errorf("the online recorder at github.com/%s has no %s data yet", c.Repo, faction)
	}
	if m, cerr := loadMarket(cache); cerr == nil && len(m.Items) > 0 {
		return m, err
	}
	return nil, err
}

func update() (string, error) {
	c, err := loadConfig()
	if err != nil {
		return "", err
	}
	unlock, err := lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	var set umbralSet
	var z *blizzard
	var warn error
	ready := false
	prepare := func() error { // only needed when this PC does the recording
		if ready {
			return nil
		}
		if set, err = umbralFindSet(c); err != nil {
			return err
		}
		if c.KeyID != "" {
			secret, err := unprotect(c.KeySeal)
			if err == nil {
				z, err = blizzardLogin(c, string(secret))
			}
			if err != nil {
				warn = err
			}
		}
		ready = true
		return nil
	}
	local := func(faction string) (*Market, error) {
		if err := prepare(); err != nil {
			return nil, err
		}
		path := filepath.Join(home(), "data", fileName(c.Region, c.Ruleset, faction))
		m, err := loadMarket(path)
		if err != nil {
			return nil, err
		}
		m.House = set.house(faction)
		// Umbral Market asks for at most one request per house an hour.
		if time.Now().Unix()-m.UmbralAt >= 55*60 {
			rows, ts, err := umbralItems(c, set.Set, faction)
			if err != nil {
				return nil, err
			}
			m.UmbralAt = time.Now().Unix()
			m.learnSuffixes(rows)
			if ts > m.Time {
				m.addPrices(umbralQuotes(rows), ts)
			}
		}
		if z != nil {
			if _, err := readHouse(z, m, c.Ruleset); err != nil && (faction != neutral || warn == nil) {
				warn = err
			}
		}
		if err := m.save(path); err != nil {
			return nil, fmt.Errorf("couldn't save price history: %w", err)
		}
		return m, nil
	}
	var out strings.Builder
	out.WriteString("-- Rewritten by the FlipWheel price program. Data by Umbral Market, https://umbralmarket.com/forever\nFlipWheel_Data = {}\n")
	total, hours, online, later := 0, 0, false, ""
	markets := map[string]*Market{}
	importing, pastDone, pastTodo := false, 0, 0
	for _, faction := range c.markets() {
		var m *Market
		if c.Repo != "" {
			var w error
			m, w = fromRecorder(c, faction)
			if faction == neutral && m == nil {
				later = "\nBooty Bay has prices but no sales counts, because the online recorder doesn't record it yet."
			} else if w != nil {
				warn = w
			}
			online = online || m != nil
		}
		if m == nil {
			if m, err = local(faction); err != nil {
				if faction == neutral { // the home auction house matters more
					later = "\nBooty Bay prices couldn't be read this time."
					continue
				}
				return "", err
			}
		}
		if c.Past {
			p := loadPast(pastPath(c, faction))
			m.merge(p)
			if !p.Ended {
				importing = true
				pastDone, pastTodo = pastDone+len(p.Done), pastTodo+p.Todo
			}
		}
		markets[faction] = m
		text, n := m.lua(c, faction)
		out.WriteString(text)
		total += n
		if faction != neutral {
			hours = max(hours, len(m.Hours))
		}
	}
	dest := filepath.Join(c.WoW, "Interface", "AddOns", "FlipWheel_Prices", "Prices.lua")
	if err := writeFile(dest, []byte(out.String())); err != nil {
		return "", fmt.Errorf("couldn't write the price file: %w", err)
	}
	if err := writeTrends(c, markets); err != nil && warn == nil {
		warn = fmt.Errorf("the trends page wasn't updated: %w", err)
	}
	if _, err := collectLogs(c); err != nil {
		logf("trade log: %v", err)
	} else if err := watchPrices(markets); err != nil {
		logf("trade log prices: %v", err)
	}
	msg := fmt.Sprintf("Prices updated: %d items.", total)
	if online {
		msg += "\nSales counts come from your online recorder."
	}
	if hours > 0 {
		msg += fmt.Sprintf("\nSales counts cover %d of the last %d hours.", hours, keepHours)
	} else if c.KeyID == "" && !online {
		msg += "\nNo sales counts, because no online recorder or Blizzard key is set up."
	} else {
		msg += "\nSales counts start with the next update."
	}
	msg += later
	if importing {
		if pastTodo > 0 {
			msg += fmt.Sprintf("\nPast prices: %d of %d suffix versions imported so far.", pastDone, pastTodo)
		}
		startImport() // does nothing if it is already running
	}
	if warn != nil {
		msg += fmt.Sprintf("\n\nNote: %v.", warn)
	}
	return msg + "\n\nIf the game is open, type /reload to load them.", nil
}

// record is one run of the online recorder. It only saves when Blizzard has published a new list.
func record() (string, error) {
	b, err := os.ReadFile(env("FW_RECORDER", "recorder.json"))
	if err != nil {
		return "", err
	}
	c := &Config{}
	if err := json.Unmarshal(b, c); err != nil {
		return "", fmt.Errorf("recorder.json: %w", err)
	}
	if _, ok := rulesetIDs[c.Ruleset]; !ok || c.Region != "us" && c.Region != "eu" || len(c.Factions) == 0 {
		return "", errors.New("recorder.json has an unknown region, ruleset or faction")
	}
	c.KeyID = strings.TrimSpace(os.Getenv("BLIZZARD_ID"))
	secret := strings.TrimSpace(os.Getenv("BLIZZARD_SECRET"))
	if c.KeyID == "" || secret == "" {
		return "", errors.New("the secrets BLIZZARD_ID and BLIZZARD_SECRET aren't both set. Add them under Settings > Secrets and variables > Actions")
	}
	z, err := blizzardLogin(c, secret)
	if err != nil {
		return "", err
	}
	var lines []string
	var failed error
	for _, faction := range c.Factions {
		path := filepath.Join(env("FW_DATA", "data"), fileName(c.Region, c.Ruleset, faction))
		m, err := loadMarket(path)
		if err != nil {
			return "", err
		}
		// names of items and suffixes rarely change, so four times a day is plenty
		if time.Now().Unix()-m.UmbralAt >= 6*3600 {
			if err := func() error {
				set, err := umbralFindSet(c)
				if err != nil {
					return err
				}
				rows, _, err := umbralItems(c, set.Set, faction)
				if err != nil {
					return err
				}
				m.learnSuffixes(rows)
				m.House, m.UmbralAt = set.house(faction), time.Now().Unix()
				return nil
			}(); err != nil {
				if m.House == 0 || len(m.Bonus) == 0 {
					return "", err
				}
				logf("names not refreshed: %v", err)
			}
		}
		changed, err := readHouse(z, m, c.Ruleset)
		if err != nil { // one house failing must not lose the others' new data
			failed = err
			logf("%s: %v", faction, err)
			continue
		}
		at := time.Unix(m.ListTime, 0).UTC().Format("Jan 2 15:04 UTC")
		if !changed {
			lines = append(lines, fmt.Sprintf("%s: nothing new since %s.", faction, at))
			continue
		}
		if err := m.save(path); err != nil {
			return "", err
		}
		var sold int64
		for _, it := range m.Items {
			sold += it.over(int32(m.Time/86400), 7, 0).sold
		}
		lines = append(lines, fmt.Sprintf("%s: saved the list of %s. %d auctions, about %d units sold in 7 days, %d of %d hours covered.",
			faction, at, len(m.Listings), sold, len(m.Hours), keepHours))
	}
	if len(lines) == 0 && failed != nil {
		return "", failed
	}
	msg := strings.Join(lines, "\n")
	if p := os.Getenv("GITHUB_STEP_SUMMARY"); p != "" {
		os.WriteFile(p, []byte(msg+"\n"), 0o644)
	}
	return msg, nil
}
