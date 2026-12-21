package journal

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/confighubai/confighub-mini-plugin/internal/cubclient"
)

const sharedHubOffer = "shared-hub-needed"

var collaborationNeed = regexp.MustCompile(`(?i)\b(?:can|could|how (?:can|do)|let|have|need|want)\b[^.!?\n]{0,35}\b(?:a teammate|a colleague|another person|another (?:computer|machine|laptop)|a second (?:computer|machine|laptop)|ci(?: job)?)\b[^.!?\n]{0,40}\b(?:approve|review|read|pull|apply|deploy|access)\b[^.!?\n]{0,35}\b(?:change|proposal|settings|config(?:uration)?|production|live|revision|hub)\b`)
var collaborationDecline = regexp.MustCompile(`(?i)\b(?:don't|do not|doesn't|does not|no longer|without|never|shouldn't|should not)\b`)

func (s session) offerSharedHub(now time.Time, out io.Writer) error {
	if !tipsOn() || hubSuggestionsOff(s.project) || !adopted(s.project) {
		return nil
	}
	var prompt string
	for _, e := range s.entries() {
		if e.What == "prompt" {
			prompt = strings.ReplaceAll(e.Text, "’", "'")
		}
	}
	if !collaborationNeed.MatchString(prompt) || collaborationDecline.MatchString(prompt) {
		return nil
	}
	shown := readTips(s.project)
	if !shown[sharedHubOffer].IsZero() || !currentHubIsLocal() {
		return nil
	}
	const line = "ConfigHub plugin: If a teammate or another machine needs these settings, you can copy this app to a hub they can reach. See https://github.com/confighubai/confighub-mini-plugin/blob/main/docs/from-plugin-to-confighub.md#step-3-your-organizations-confighub"
	// The tip belongs to the person even when their agent cannot append to
	// the signed record. Remember it with the other project offers.
	shown[sharedHubOffer] = now
	writeTips(s.project, shown)
	countTip(sharedHubOffer, true, now)
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": line})
}

func currentHubIsLocal() bool {
	if server := os.Getenv("CUB_SERVER"); server != "" {
		return cubclient.OnThisMachine(server)
	}
	cub := installedCub()
	if cub == "" {
		return false
	}
	if strings.HasPrefix(cub, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		cub = filepath.Join(home, strings.TrimPrefix(cub, "~/"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// context get reads the current credential configuration locally.
	b, err := exec.CommandContext(ctx, cub, "context", "get", "-o", "json").Output()
	var active struct {
		Coordinate cubclient.Coordinate `json:"coordinate"`
	}
	return err == nil && json.Unmarshal(b, &active) == nil &&
		cubclient.OnThisMachine(active.Coordinate.ServerURL)
}
