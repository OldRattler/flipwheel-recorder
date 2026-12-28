package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

var rulesetIDs = map[string]int{"pvp": 1, "normal": 2, "rp": 3, "rppvp": 15}

const userAgent = "FlipWheel/1.0 (personal WoW Forever addon)"

var client = &http.Client{Timeout: 3 * time.Minute}

type httpError struct {
	code int
	host string
}

func (e *httpError) Error() string { return fmt.Sprintf("%s answered with error %d", e.host, e.code) }

func do(req *http.Request) ([]byte, http.Header, error) {
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("couldn't reach %s: %w", req.URL.Host, errors.Unwrap(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("the download from %s was cut off", req.URL.Host)
	}
	if resp.StatusCode != 200 {
		return nil, nil, &httpError{resp.StatusCode, req.URL.Host}
	}
	return b, resp.Header, nil
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// Umbral Market ---------------------------------------------------------

type umbralRow struct {
	id       int
	bkey     string
	suffix   string // lower case
	name     string
	low, qty int
}

func umbralGet(path string, q url.Values, out any) error {
	req, _ := http.NewRequest("GET", env("FW_UMBRAL", "https://umbralmarket.com/api/forever/v1")+path+"?"+q.Encode(), nil)
	b, _, err := do(req)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, out); err != nil {
		return errors.New("Umbral Market sent something unexpected")
	}
	return nil
}

type umbralSet struct {
	Set     string         `json:"set"`
	Ruleset string         `json:"ruleset"`
	Houses  map[string]any `json:"houses"`
}

func (s umbralSet) house(faction string) int {
	switch v := s.Houses[faction].(type) {
	case float64:
		return int(v)
	case map[string]any:
		for _, k := range []string{"id", "house"} {
			if f, ok := v[k].(float64); ok {
				return int(f)
			}
		}
	}
	return 0
}

func umbralFindSet(c *Config) (umbralSet, error) {
	var h struct {
		Sets []umbralSet `json:"sets"`
	}
	if err := umbralGet("/houses", url.Values{"region": {c.Region}}, &h); err != nil {
		return umbralSet{}, err
	}
	for _, s := range h.Sets {
		if s.Ruleset == c.Ruleset {
			return s, nil
		}
	}
	return umbralSet{}, fmt.Errorf("Umbral Market has no %s %s auction house", strings.ToUpper(c.Region), c.Ruleset)
}

func num(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return int(f)
	}
	return 0
}

// umbralItems reads one house. Columns are found by name, so added or moved columns don't matter.
func umbralItems(c *Config, set, faction string) (rows []umbralRow, ts int64, err error) {
	var p struct {
		TS     float64  `json:"ts"`
		Fields []string `json:"fields"`
		Rows   [][]any  `json:"rows"`
	}
	if err = umbralGet("/items", url.Values{"region": {c.Region}, "set": {set}, "faction": {faction}}, &p); err != nil {
		return
	}
	col := map[string]int{}
	for i, f := range p.Fields {
		col[f] = i
	}
	for _, need := range []string{"id", "bkey", "sfx", "minp", "qty"} {
		if _, ok := col[need]; !ok {
			return nil, 0, fmt.Errorf("Umbral Market changed its format (no %q column)", need)
		}
	}
	for _, r := range p.Rows {
		if len(r) < len(p.Fields) {
			continue
		}
		row := umbralRow{id: num(r[col["id"]]), low: num(r[col["minp"]]), qty: num(r[col["qty"]])}
		switch b := r[col["bkey"]].(type) {
		case string:
			row.bkey = b
		case float64:
			row.bkey = strconv.Itoa(int(b))
		}
		if s, ok := r[col["sfx"]].(string); ok {
			row.suffix = strings.ToLower(strings.TrimSpace(s))
		}
		if i, ok := col["name"]; ok {
			row.name, _ = r[i].(string)
		}
		if row.id > 0 && row.low > 0 {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, 0, errors.New("Umbral Market sent an empty price list")
	}
	return rows, int64(p.TS), nil
}

// Blizzard --------------------------------------------------------------

type blizzard struct{ token, region string }

func blizzardLogin(c *Config, secret string) (*blizzard, error) {
	req, _ := http.NewRequest("POST", env("FW_OAUTH", "https://oauth.battle.net/token"), strings.NewReader("grant_type=client_credentials"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(c.KeyID, secret)
	b, _, err := do(req)
	var he *httpError
	if errors.As(err, &he) && (he.code == 401 || he.code == 400) {
		return nil, errors.New("Blizzard didn't accept the key. Run FlipWheel Setup again and paste it again")
	}
	if err != nil {
		return nil, err
	}
	var t struct {
		Token string `json:"access_token"`
	}
	if json.Unmarshal(b, &t); t.Token == "" {
		return nil, errors.New("Blizzard's sign-in sent something unexpected")
	}
	return &blizzard{t.Token, c.Region}, nil
}

type auction struct {
	ID   int64 `json:"id"`
	Item struct {
		ID    int   `json:"id"`
		Bonus []int `json:"bonus_lists"`
	} `json:"item"`
	Quantity  int    `json:"quantity"`
	UnitPrice int64  `json:"unit_price"`
	Buyout    int64  `json:"buyout"`
	TimeLeft  string `json:"time_left"`
}

func (z *blizzard) house(ruleset, house int) ([]auction, time.Time, error) {
	get := func(suffix string) ([]auction, time.Time, error) {
		base := env("FW_BLIZZARD", "https://"+z.region+".api.blizzard.com")
		req, _ := http.NewRequest("GET", fmt.Sprintf("%s/data/wow/ruleset/%d/auctions/%d%s?namespace=dynamic-forever-%s&locale=en_US",
			base, ruleset, house, suffix, z.region), nil)
		req.Header.Set("Authorization", "Bearer "+z.token)
		b, h, err := do(req)
		if err != nil {
			return nil, time.Time{}, err
		}
		var p struct {
			Auctions []auction `json:"auctions"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, time.Time{}, errors.New("Blizzard sent something unexpected")
		}
		at, err := http.ParseTime(h.Get("Last-Modified"))
		if err != nil {
			at = time.Now()
		}
		return p.Auctions, at, nil
	}
	list, at, err := get("")
	if err != nil {
		return nil, at, err
	}
	if len(list) == 0 {
		return nil, at, errors.New("Blizzard sent an empty auction list")
	}
	goods, _, err := get("/commodities")
	var he *httpError
	if errors.As(err, &he) && he.code == 404 {
		err = nil
	}
	return append(list, goods...), at, err
}
