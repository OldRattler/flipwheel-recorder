// FlipWheel price program. Once an hour it downloads auction prices and writes them where the addon reads them.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	WoW      string   `json:"wow"` // the _forever_ folder
	Region   string   `json:"region"`
	Ruleset  string   `json:"ruleset"`
	Factions []string `json:"factions"`
	Repo     string   `json:"repo,omitempty"` // "name/repository" of the online recorder
	Past     bool     `json:"past,omitempty"` // import prices from before recording began
	KeyID    string   `json:"key_id,omitempty"`
	KeySeal  []byte   `json:"key_seal,omitempty"` // the secret, encrypted for this Windows user
}

// neutral is the Blackwater house of Booty Bay, Gadgetzan and Everlook. Everyone can use it, so it always comes along.
const neutral = "neutral"

func (c *Config) markets() []string {
	for _, f := range c.Factions {
		if f == neutral {
			return c.Factions
		}
	}
	return append(append([]string{}, c.Factions...), neutral)
}

func home() string {
	if d := os.Getenv("FLIPWHEEL_HOME"); d != "" {
		return d
	}
	base, err := os.UserConfigDir()
	if l := os.Getenv("LOCALAPPDATA"); l != "" {
		base, err = l, nil
	}
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "FlipWheel")
}

func loadConfig() (*Config, error) {
	b, err := os.ReadFile(filepath.Join(home(), "config.json"))
	if err != nil {
		return nil, errors.New("FlipWheel isn't set up yet. Run FlipWheel Setup first")
	}
	c := &Config{}
	return c, json.Unmarshal(b, c)
}

func (c *Config) save() error {
	b, _ := json.MarshalIndent(c, "", "  ")
	return writeFile(filepath.Join(home(), "config.json"), b)
}

// writeFile replaces a file in one step, so the game never reads half of one.
func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func logf(format string, a ...any) {
	line := time.Now().Format("2006-01-02 15:04:05 ") + fmt.Sprintf(format, a...) + "\n"
	fmt.Fprint(os.Stderr, line)
	path := filepath.Join(home(), "log.txt")
	if st, err := os.Stat(path); err == nil && st.Size() > 300_000 {
		os.Rename(path, path+".old")
	}
	os.MkdirAll(home(), 0o755)
	if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(line)
		f.Close()
	}
}

// configure takes its answers from the setup program through environment variables, so the secret
// never shows up in a command line.
func configure() error {
	c, err := loadConfig()
	if err != nil {
		c = &Config{}
	}
	c.WoW = strings.TrimSpace(os.Getenv("FW_WOW"))
	c.Region = os.Getenv("FW_REGION")
	c.Ruleset = os.Getenv("FW_RULESET")
	c.Factions = strings.Split(os.Getenv("FW_FACTIONS"), ",")
	if _, ok := rulesetIDs[c.Ruleset]; !ok || (c.Region != "us" && c.Region != "eu") {
		return errors.New("setup passed an unknown region or server type")
	}
	if st, err := os.Stat(filepath.Join(c.WoW, "Interface", "AddOns")); err != nil || !st.IsDir() {
		return fmt.Errorf("no AddOns folder in %s", c.WoW)
	}
	c.Repo, err = cleanRepo(os.Getenv("FW_REPO"))
	if err != nil {
		return err
	}
	c.Past = os.Getenv("FW_PAST") == "1"
	id, secret := strings.TrimSpace(os.Getenv("FW_KEY_ID")), strings.TrimSpace(os.Getenv("FW_KEY_SECRET"))
	if id != "" && secret != "" {
		seal, err := protect([]byte(secret))
		if err != nil {
			return fmt.Errorf("couldn't store the Blizzard key: %w", err)
		}
		c.KeyID, c.KeySeal = id, seal
	}
	return c.save()
}

func main() {
	cmd := "update"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	msg := ""
	switch cmd {
	case "configure":
		err = configure()
	case "install-task":
		err = installTask()
	case "remove-task":
		err = removeTask()
	case "update", "update-show":
		msg, err = update()
	case "log":
		msg, err = saveLog()
	case "import":
		msg, err = importPast()
	case "trends":
		err = openTrends()
	case "record": // the online recorder
		msg, err = record()
	default:
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		logf("%s: %v", cmd, err)
	} else if msg != "" {
		logf("%s", strings.ReplaceAll(msg, "\n", " "))
	}
	if cmd == "trends" && err != nil {
		messageBox("FlipWheel trends", err.Error(), true)
	}
	if cmd == "log" {
		if err != nil {
			messageBox("FlipWheel log", err.Error(), true)
		} else {
			messageBox("FlipWheel log", msg, false)
			showFile(logFile())
		}
	}
	if cmd == "update-show" {
		if err != nil {
			messageBox("FlipWheel prices", "The update didn't work:\n\n"+err.Error()+"\n\nDetails are in "+filepath.Join(home(), "log.txt"), true)
		} else {
			messageBox("FlipWheel prices", msg, false)
		}
	}
	if err != nil {
		os.Exit(1)
	}
}
