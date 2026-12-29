package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The trade log. The addon writes one line per event into the game's saved settings and only keeps the newest ones.
// This copies new lines into a permanent file, keeps the price history of every item in it, and puts it all into one
// text file for sharing. Account and character names are left out.

const (
	watchDays = 45  // how long a logged item's price is followed after it was last mentioned
	watchKeep = 120 // days of 3-hour prices kept
)

const logLegend = `Copper everywhere (10000 = 1 gold). Times are Unix seconds, UTC. "k" is item id:suffix, "a" an auction, "r" the recommendation it came from.
Event lines are number;time;kind;name=value...
visit    auction house opened: gold on hand, bags and listed (half of fair price), at = which house, age = price age in minutes, hours = hours of sales data (nage, nhours: neutral house)
rec      a recommendation: cost and sell each, win = chance to sell within "days", exp = expected profit each, gain if sold, loss if not, fees = expected lost deposits,
         rank, ticked; believed = price it counted on (2.7 and newer), alone=1: no other listing; its inputs: fair, alpha/beta = sales rate a day as a gamma distribution, usual, avg = average sale, low, sold7, new7, qty, rival, ahead, vendor
miss     ticked but not bought, and why
buy      bought: paid in total, src = best (Best Trades) or another list
list     auction made: try = failed listings before this one, normal = normal price, times = ask / normal, test = side of the price test (1 = 0.85x, 2 = 1.18x),
         wanted = suffix buyers look for, set = version of the numbers in Ladder.lua. To tune: per price step, sold share x price; pool with the demand
         lines (worth about 20 tries), look for the best average gold per try, and move a number at most a quarter at a time. ask each (own=1: you set it yourself, suggest = FlipWheel's price), dep = deposit, waited = minutes since bought, move/value = auction-or-vendor verdict and auction value, from=seen: made in the game's own window
look     own auction still up: low = cheapest known then (includes your own), secs = time left
rival    live check: cheapest from someone else, under=1 when it undercuts
end      first sign an auction ended: why, after = minutes since listed (at the latest)
mail     the letter with exact money: got = sale price, cut, dep = deposit, sent = when. An expired or canceled auction loses its dep
vendor   sold to a vendor; value and fair show what an auction might have brought
local    the same moment on the player's own clock. visit also has the game server's clock (server)
Activity lines are house;kind of item;from;to;local time of to;auctions sold;units sold;copper paid;new auctions;auctions up;price level.
         One line per comparison of two auction lists, usually an hour apart; longer gaps spread over all hours in them. Price level = cheapest price now
         against the usual one, the middle item of its kind (1 = normal, 0 = unknown). Use it to find busy and expensive hours and weekdays.
Demand lines (suffix gear, from the recorder) are demand;house;week;suffix;worth 1g or more;place;price step;listing hours;sold;copper paid.
         place: 0 the only one of its version, 1 cheapest of several, 2 not the cheapest. Price step = price / worth: 0 under .5, 1 under .8, 2 under 1.25,
         3 under 2, 4 under 3, 5 under 4, 6 under 6, 7 under 10, 8 above. Sale lines are sale;house;time;local;k;price;worth;place.
Market lines are house;k;name;days=day:min:average:max:sold:average sale:newly listed,...;lows=time:cheapest,... (day = days since 1970; sales are estimates from the recorder)`

var (
	savedLine = regexp.MustCompile(`^"(\d+;\d+;[a-z]+[^"\\]*)",?(\s*--.*)?$`)
	savedID   = regexp.MustCompile(`\["id"\]\s*=\s*"([0-9a-f]+)"`)
)

// parseSaved finds the log in the game's saved settings.
func parseSaved(b string) (id string, lines []string) {
	at := strings.Index(b, "FlipWheelLog = {")
	if at < 0 {
		return
	}
	b = b[at:]
	if m := savedID.FindStringSubmatch(b); m != nil {
		id = m[1]
	}
	sc := bufio.NewScanner(strings.NewReader(b))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if m := savedLine.FindStringSubmatch(strings.TrimSpace(sc.Text())); m != nil {
			lines = append(lines, m[1])
		}
	}
	return
}

func seq(line string) int {
	n, _ := strconv.Atoi(line[:max(strings.IndexByte(line, ';'), 0)])
	return n
}

func logDir() string  { return filepath.Join(home(), "tradelog") }
func logFile() string { return filepath.Join(desktop(), "FlipWheel log.txt") }

func readLines(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if seq(l) > 0 {
			out = append(out, l)
		}
	}
	return out
}

// collectLogs adds new events to the permanent copy. It returns when the game last saved the log.
func collectLogs(c *Config) (saved time.Time, err error) {
	files, _ := filepath.Glob(filepath.Join(globEscape(c.WoW), "WTF", "Account", "*", "SavedVariables", "FlipWheel.lua"))
	for _, f := range files {
		b, e := os.ReadFile(f)
		if e != nil {
			err = e
			continue
		}
		id, lines := parseSaved(string(b))
		if id == "" || len(lines) == 0 {
			continue
		}
		if st, e := os.Stat(f); e == nil && st.ModTime().After(saved) {
			saved = st.ModTime()
		}
		path := filepath.Join(logDir(), id+".txt")
		old := readLines(path)
		last := 0
		if len(old) > 0 {
			last = seq(old[len(old)-1])
		}
		n := len(old)
		for _, l := range lines {
			if seq(l) > last {
				old = append(old, l)
			}
		}
		if len(old) > n {
			if e := writeFile(path, []byte(strings.Join(old, "\n")+"\n")); e != nil {
				err = e
			}
		}
	}
	return
}

func globEscape(s string) string {
	if os.PathSeparator == '\\' {
		return s // Windows paths can't hold * or ?, and there a backslash doesn't escape
	}
	return regexp.MustCompile(`[*?\[\\]`).ReplaceAllString(s, `\$0`)
}

func allLogs() map[string][]string {
	out := map[string][]string{}
	files, _ := filepath.Glob(filepath.Join(globEscape(logDir()), "*.txt"))
	for _, f := range files {
		if l := readLines(f); len(l) > 0 {
			out[strings.TrimSuffix(filepath.Base(f), ".txt")] = l
		}
	}
	return out
}

func field(line, name string) string {
	at := strings.Index(line, ";"+name+"=")
	if at < 0 {
		return ""
	}
	v, _, _ := strings.Cut(line[at+len(name)+2:], ";")
	return v
}

// logged lists the items in the log, with the last time each was mentioned.
func logged(logs map[string][]string) map[string]int64 {
	out := map[string]int64{}
	for _, lines := range logs {
		for _, l := range lines {
			if k := field(l, "k"); k != "" {
				t, _ := strconv.ParseInt(strings.SplitN(l, ";", 3)[1], 10, 64)
				out[k] = max(out[k], t)
			}
		}
	}
	return out
}

type watched map[string]map[int32]int32 // "horde;1:of the bear" -> 3-hour slot -> cheapest

func watchPath() string { return filepath.Join(home(), "tradelog", "prices.json") }

func loadWatch() (watched, error) {
	w := watched{}
	b, err := os.ReadFile(watchPath())
	if os.IsNotExist(err) {
		return w, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &w)
	}
	return w, err
}

// watchPrices follows the logged items, because the market file only holds a week of 3-hour prices.
func watchPrices(markets map[string]*Market) error {
	items := logged(allLogs())
	if len(items) == 0 {
		return nil
	}
	w, err := loadWatch()
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	for house, m := range markets {
		for k, t := range items {
			it := m.Items[k]
			if it == nil || now-t > watchDays*86400 {
				continue
			}
			key := house + ";" + k
			if w[key] == nil {
				w[key] = map[int32]int32{}
			}
			for _, p := range it.Lows {
				w[key][p.Bin] = p.Low
			}
		}
	}
	oldest := int32((now - watchKeep*86400) / 3600 / binHours)
	for key, lows := range w {
		for bin := range lows {
			if bin < oldest {
				delete(lows, bin)
			}
		}
		if len(lows) == 0 {
			delete(w, key)
		}
	}
	b, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return writeFile(watchPath(), b)
}

// savedMarkets reads the prices of the last update, without going online.
func savedMarkets(c *Config) map[string]*Market {
	out := map[string]*Market{}
	for _, house := range c.markets() {
		name := fileName(c.Region, c.Ruleset, house)
		for _, f := range []string{"online-" + name, name} {
			if m, err := loadMarket(filepath.Join(home(), "data", f)); err == nil && len(m.Items) > 0 {
				out[house] = m
				break
			}
		}
	}
	return out
}

func saveLog() (string, error) {
	c, err := loadConfig()
	if err != nil {
		return "", err
	}
	unlock, err := lock() // the hourly update uses the same files
	if err != nil {
		return "", err
	}
	defer unlock()
	saved, err := collectLogs(c)
	if err != nil {
		return "", fmt.Errorf("the game's saved log couldn't be read: %w", err)
	}
	logs := allLogs()
	if len(logs) == 0 {
		return "", errors.New("There is no log yet.\n\nVisit the auction house with FlipWheel 2.4 or newer, then type /reload or log out. The game only saves the log then.")
	}
	markets := savedMarkets(c)
	if err := watchPrices(markets); err != nil {
		return "", err
	}
	w, err := loadWatch()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	zone, offset := time.Now().Zone()
	fmt.Fprintf(&b, "FLIPWHEEL TRADE LOG\nmade=%s\ntime zone=%s (UTC%+.1f)\nsaved by the game=%s\nregion=%s ruleset=%s\n\n%s\n",
		time.Now().UTC().Format(time.RFC3339), zone, float64(offset)/3600, saved.UTC().Format(time.RFC3339), c.Region, c.Ruleset, logLegend)
	count := map[string]int{}
	var ids []string
	for id := range logs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		fmt.Fprintf(&b, "\n[events %s]\n", id)
		for _, l := range logs[id] {
			f := strings.SplitN(l, ";", 3)
			at, _ := strconv.ParseInt(f[1], 10, 64)
			b.WriteString(l + ";local=" + localTime(at) + "\n")
			kind := strings.SplitN(l, ";", 4)[2]
			if kind == "end" {
				kind = field(l, "why")
			}
			count[kind]++
		}
	}
	b.WriteString("\n[activity]\n")
	for _, house := range c.markets() {
		if m := markets[house]; m != nil {
			b.WriteString(activityText(house, m))
		}
	}
	items := logged(logs)
	b.WriteString("\n[demand]\n")
	for _, house := range c.markets() {
		if m := markets[house]; m != nil {
			b.WriteString(demandText(house, m, items))
		}
	}
	b.WriteString("\n[market]\n")
	var keys []string
	for k := range items {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, house := range c.markets() {
		m := markets[house]
		if m == nil {
			continue
		}
		fmt.Fprintf(&b, "house=%s prices of=%d hours with sales data=%d\n", house, m.Time, len(m.Hours))
		for _, k := range keys {
			it, lows := m.Items[k], w[house+";"+k]
			if it == nil && len(lows) == 0 {
				continue
			}
			ids, suffix, _ := strings.Cut(k, ":")
			id, _ := strconv.Atoi(ids)
			fmt.Fprintf(&b, "%s;%s;%s;days=", house, k, strings.TrimSpace(m.Names[id]+" "+suffix))
			if it != nil {
				for _, d := range it.Days {
					if int64(d.Day) < m.Time/86400-watchKeep {
						continue
					}
					var avg, sale int64
					if d.N > 0 {
						avg = d.Sum / d.N
					}
					if d.Sold > 0 {
						sale = d.Value / d.Sold
					}
					fmt.Fprintf(&b, "%d:%d:%d:%d:%d:%d:%d,", d.Day, d.Min, avg, d.Max, d.Sold, sale, d.Listed)
				}
			}
			b.WriteString(";lows=")
			var bins []int
			for bin := range lows {
				bins = append(bins, int(bin))
			}
			sort.Ints(bins)
			for _, bin := range bins {
				fmt.Fprintf(&b, "%d:%d,", int64(bin)*binHours*3600, lows[int32(bin)])
			}
			b.WriteByte('\n')
		}
	}
	if err := writeFile(logFile(), []byte(b.String())); err != nil {
		return "", fmt.Errorf("the log couldn't be saved to the desktop: %w", err)
	}
	when := ""
	if !saved.IsZero() {
		when = "\n\nThe game last saved it " + saved.Format("Jan 2 at 3:04 PM") + ". If you have played since then, type /reload in the game and run this again."
	}
	return fmt.Sprintf("\"FlipWheel log.txt\" is on your desktop. Drag it into the chat with Claude.\n\n%d recommendations, %d purchases, %d auctions listed, %d sold, %d expired.%s",
		count["rec"], count["buy"], count["list"], count["sold"], count["expired"], when), nil
}
