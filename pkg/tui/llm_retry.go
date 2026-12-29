package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/xilistudios/lele/pkg/tui/i18n"
)

func formatLLMRetryNotice(meta map[string]string) string {
	attempt, _ := strconv.Atoi(meta["attempt"])
	maxAttempts, _ := strconv.Atoi(meta["max_attempts"])
	waitMS, _ := strconv.ParseInt(meta["wait_ms"], 10, 64)

	parts := []string{"⏳ " + i18n.T("tui.llmRetry")}
	if attempt > 0 && maxAttempts > 0 {
		parts = append(parts, fmt.Sprintf("(%d/%d)", attempt, maxAttempts))
	}
	if waitMS > 0 {
		wait := (time.Duration(waitMS) * time.Millisecond).Round(time.Second)
		parts = append(parts, fmt.Sprintf("· %s", wait))
	}
	if errText := strings.TrimSpace(meta["error"]); errText != "" {
		parts = append(parts, "· "+errText)
	}
	return strings.Join(parts, " ")
}
