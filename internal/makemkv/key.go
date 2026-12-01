package makemkv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrKeyRejected means MakeMKV reported that its activation key is invalid or
// that the evaluation period it allows without one has run out. It is a
// distinct error because the pipeline can fix it: when no key is configured,
// it fetches the current beta key and retries the operation.
var ErrKeyRejected = errors.New("makemkv: the activation key was rejected")

// BetaKeyURL is the forum post where the MakeMKV author publishes the current
// beta key. The key changes from month to month.
const BetaKeyURL = "https://forum.makemkv.com/forum/viewtopic.php?f=5&t=1053"

// betaKeyPattern finds the beta key in the forum page. A beta key starts with
// "T-" and is followed by 66 characters. The character class matches the one
// the forum post uses; a permanent key starts with "M-" and is entered by the
// operator instead of being scraped.
var betaKeyPattern = regexp.MustCompile(`\bT-[A-Za-z0-9_@]{66}\b`)

// FetchBetaKey reads the MakeMKV forum page at url and returns the beta key it
// contains. The caller supplies the context, so the wait is bounded by the
// same timeout mechanism as every other external operation.
func FetchBetaKey(ctx context.Context, url string) (string, error) {
	if url == "" {
		return "", fmt.Errorf("makemkv: beta key: no URL")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("makemkv: beta key: %w", err)
	}
	request.Header.Set("User-Agent", "hanstheripper")

	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("makemkv: beta key: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("makemkv: beta key: %s returned %s", url, response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("makemkv: beta key: read %s: %w", url, err)
	}

	key := betaKeyPattern.FindString(string(body))
	if key == "" {
		return "", fmt.Errorf("makemkv: beta key: %s contains no beta key", url)
	}
	return key, nil
}

// keyProblemMessage returns the MakeMKV message that names a key problem, if
// line is one. It recognizes the codes MakeMKV uses for an invalid stored key
// and an expired evaluation period, and falls back to the message text for a
// temporary key that has expired, because that message is not tied to one of
// the codes known here.
func keyProblemMessage(line string) (string, bool) {
	kind, fields, err := splitRobotLine(line)
	if err != nil || kind != "MSG" || len(fields) < 4 {
		return "", false
	}

	code, _ := strconv.Atoi(fields[0])
	switch code {
	case 5020, // the stored activation key is invalid
		5021, // the application is too old for the evaluation period
		5052, // evaluation period expired, free functionality remains
		5055: // evaluation period expired, shareware functionality unavailable
		return fields[3], true
	}

	message := strings.ToLower(fields[3])
	if strings.Contains(message, "temporary key has expired") {
		return fields[3], true
	}
	if strings.Contains(message, "registration") && strings.Contains(message, "key") {
		return fields[3], true
	}
	if (strings.Contains(message, "activation key") ||
		strings.Contains(message, "license key")) &&
		(strings.Contains(message, "invalid") ||
			strings.Contains(message, "expired") ||
			strings.Contains(message, "not found")) {
		return fields[3], true
	}
	if strings.Contains(message, "evaluation period") &&
		(strings.Contains(message, "expired") ||
			strings.Contains(message, "not started") ||
			strings.Contains(message, "unavailable")) {
		return fields[3], true
	}
	return "", false
}
