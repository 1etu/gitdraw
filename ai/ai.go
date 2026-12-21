// Package ai talks to any OpenAI-compatible chat endpoint (Gemini, Groq,
// OpenRouter, Mistral, Ollama, ...) to design contribution-graph art and to
// write commit messages. It only uses the standard library.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	GridWeeks   = 53
	GridDays    = 7
	MinArtWidth = 4 // narrowest canvas the AI is asked to draw on

	maxMessages      = 150
	maxMessageRunes  = 100
	messagesPerBatch = 50
)

// Config describes one OpenAI-compatible provider.
type Config struct {
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	APIKey  string `json:"apiKey"`
}

// Validate reports a human-readable problem with the configuration.
func (c Config) Validate() error {
	base := strings.TrimSpace(c.BaseURL)
	if base == "" {
		return errors.New("AI base URL is empty")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("AI base URL must look like https://host/v1")
	}
	if strings.TrimSpace(c.Model) == "" {
		return errors.New("AI model name is empty")
	}
	if strings.TrimSpace(c.APIKey) == "" && !isLocalHost(u.Hostname()) {
		return errors.New("AI API key is empty")
	}
	return nil
}

func isLocalHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

var httpClient = &http.Client{Timeout: 90 * time.Second}

var thinkRe = regexp.MustCompile(`(?s)<think>.*?</think>`)

func chat(ctx context.Context, cfg Config, system, user string, temperature float64) (string, error) {
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]any{
		"model":       strings.TrimSpace(cfg.Model),
		"temperature": temperature,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
	})
	if err != nil {
		return "", err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(cfg.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach the AI provider: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))

	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "", fmt.Errorf("the AI provider rejected the API key (HTTP %d)", resp.StatusCode)
		case http.StatusTooManyRequests:
			return "", errors.New("the AI provider rate limit was reached (free tiers are limited) - wait a minute and retry")
		}
		return "", fmt.Errorf("the AI provider returned HTTP %d: %s", resp.StatusCode, snippet(data))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", fmt.Errorf("unexpected reply from the AI provider: %s", snippet(data))
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return "", fmt.Errorf("the AI provider reported: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
		return "", errors.New("the AI provider returned an empty reply")
	}
	return parsed.Choices[0].Message.Content, nil
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if utf8.RuneCountInString(s) > 200 {
		r := []rune(s)
		s = string(r[:200]) + "..."
	}
	return s
}

// extractJSON returns the outermost JSON array or object found in model output
// that may be wrapped in prose, markdown fences or <think> blocks.
func extractJSON(s string) string {
	s = thinkRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "```json", "")
	s = strings.ReplaceAll(s, "```JSON", "")
	s = strings.ReplaceAll(s, "```", "")
	start := strings.IndexAny(s, "[{")
	if start < 0 {
		return ""
	}
	closer := byte(']')
	if s[start] == '{' {
		closer = '}'
	}
	end := strings.LastIndexByte(s, closer)
	if end < start {
		return ""
	}
	return s[start : end+1]
}

// ---------------------------------------------------------------- messages

// MessageRequest describes the commit messages the user wants.
type MessageRequest struct {
	Bio            string // who the user is / what the profile is about
	Style          string // e.g. "clean conventional commits", "funny", "poetic"
	ArtDescription string // what the art shows (optional context)
	Count          int    // how many distinct messages to produce
}

const messageSystemPrompt = `You write git commit messages. Reply with ONLY a JSON array of strings - no markdown, no commentary, no numbering.`

func buildMessagePrompt(req MessageRequest, n int, used []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Write %d different git commit messages.\n", n)
	if s := strings.TrimSpace(req.Bio); s != "" {
		fmt.Fprintf(&b, "About the developer / profile: %s\n", s)
	}
	if s := strings.TrimSpace(req.ArtDescription); s != "" {
		fmt.Fprintf(&b, "Context: the commits are part of a project called \"%s\".\n", s)
	}
	style := strings.TrimSpace(req.Style)
	if style == "" {
		style = "clean, professional, varied conventional commits"
	}
	fmt.Fprintf(&b, "Style requested: %s\n", style)
	b.WriteString("Rules: one line each, 3 to 72 characters, all different from each other, believable as real day-to-day commit subjects, no quotes around them, no trailing periods unless the style needs them.\n")
	if len(used) > 0 {
		if len(used) > 15 {
			used = used[len(used)-15:]
		}
		b.WriteString("Do not repeat these: " + strings.Join(used, " | ") + "\n")
	}
	return b.String()
}

var listMarkerRe = regexp.MustCompile(`^\s*(?:[-*\x{2022}]|\d+[.)])\s+`)

func cleanMessage(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = listMarkerRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "\"'`")
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxMessageRunes {
		s = strings.TrimSpace(string([]rune(s)[:maxMessageRunes]))
	}
	return s
}

func parseStringArray(raw string) ([]string, error) {
	js := extractJSON(raw)
	if js == "" {
		return nil, errors.New("the AI reply did not contain JSON")
	}
	var arr []string
	if err := json.Unmarshal([]byte(js), &arr); err == nil {
		return arr, nil
	}
	var obj map[string][]string
	if err := json.Unmarshal([]byte(js), &obj); err == nil {
		for _, v := range obj {
			if len(v) > 0 {
				return v, nil
			}
		}
	}
	var anyArr []any
	if err := json.Unmarshal([]byte(js), &anyArr); err == nil {
		out := make([]string, 0, len(anyArr))
		for _, v := range anyArr {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	return nil, errors.New("the AI reply was not a JSON list of strings")
}

// GenerateMessages returns up to req.Count distinct commit messages. It may
// return fewer than requested; callers should cycle through the result.
func GenerateMessages(ctx context.Context, cfg Config, req MessageRequest) ([]string, error) {
	want := req.Count
	if want < 1 {
		want = 1
	}
	if want > maxMessages {
		want = maxMessages
	}

	var out []string
	seen := map[string]bool{}
	var lastErr error

	for attempt := 0; attempt < 4 && len(out) < want; attempt++ {
		n := want - len(out)
		if n > messagesPerBatch {
			n = messagesPerBatch
		}
		raw, err := chat(ctx, cfg, messageSystemPrompt, buildMessagePrompt(req, n, out), 1.0)
		if err != nil {
			if len(out) == 0 {
				return nil, err
			}
			lastErr = err
			break
		}
		items, err := parseStringArray(raw)
		if err != nil {
			lastErr = err
			continue
		}
		for _, it := range items {
			m := cleanMessage(it)
			key := strings.ToLower(m)
			if m == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, m)
		}
	}

	if len(out) == 0 {
		if lastErr == nil {
			lastErr = errors.New("the AI returned no usable messages")
		}
		return nil, lastErr
	}
	if len(out) > want {
		out = out[:want]
	}
	return out, nil
}

// Shuffled returns a copy of msgs in random order.
func Shuffled(msgs []string) []string {
	out := append([]string(nil), msgs...)
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// --------------------------------------------------------------------- art

// Cell is one painted square of the contribution graph (Level 1-4).
type Cell struct {
	Week  int `json:"week"`
	Day   int `json:"day"`
	Level int `json:"level"`
}

// Art is a 7-row picture (53 columns by default, or the width that was asked
// for); every character is '0'..'4'.
type Art struct {
	Rows []string `json:"rows"`
}

// Cells lists the non-empty squares of the picture.
func (a Art) Cells() []Cell {
	var cells []Cell
	for day, row := range a.Rows {
		for week := 0; week < len(row); week++ {
			if lv := int(row[week] - '0'); lv >= 1 && lv <= 4 {
				cells = append(cells, Cell{Week: week, Day: day, Level: lv})
			}
		}
	}
	return cells
}

// ArtRequest asks the model for a picture.
type ArtRequest struct {
	Prompt   string
	Previous []string // rows of the picture being refined (optional)
	Feedback string   // what to change (optional)
	Width    int      // columns (weeks) available; 0 means the full 53
}

func clampWidth(w int) int {
	switch {
	case w <= 0 || w > GridWeeks:
		return GridWeeks
	case w < MinArtWidth:
		return MinArtWidth
	}
	return w
}

func centerRow(row string, width int) string {
	pad := width - len(row)
	if pad < 0 {
		return row[:width]
	}
	left := pad / 2
	return strings.Repeat("0", left) + row + strings.Repeat("0", pad-left)
}

func artSystemPrompt(width int) string {
	example := ""
	if width >= 8 {
		heart := []string{"04400440", "44444444", "44444444", "04444440", "00444400", "00044000", "00000000"}
		rows := make([]string, len(heart))
		for i, r := range heart {
			rows[i] = `"` + centerRow(r, width) + `"`
		}
		example = "\nExample for \"a heart\":\n{\"rows\": [" + strings.Join(rows, ",") + "]}"
	}
	narrow := ""
	if width < GridWeeks {
		narrow = fmt.Sprintf(" The canvas is only %d columns wide, so keep the design simple and make it fill that width.", width)
	}
	return fmt.Sprintf(`You design pixel art for the GitHub contribution graph: a grid of 7 rows (row 1 = Sunday at the top ... row 7 = Saturday at the bottom) and %[1]d columns (weeks, oldest on the left).
Each cell is one digit: 0 = empty, 1-4 = increasingly dark green (4 is the darkest).
Reply with ONLY a JSON object {"rows": [...]} holding exactly 7 strings, each EXACTLY %[1]d characters made of the digits 0-4. No markdown, no commentary.
Design tips: only 7 pixels of height exist, so use bold, simple shapes; use 4 for the main shape and 1-3 for shading or outline detail; leave empty space (0) around the subject; centre the subject horizontally unless the user asks for a wide scene, pattern or border. Letters are about 5 cells wide and 7 tall with one empty column between them.%[2]s%[3]s`, width, narrow, example)
}

func buildArtPrompt(req ArtRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Draw: %s\n", strings.TrimSpace(req.Prompt))
	if len(req.Previous) == GridDays {
		b.WriteString("This is the current picture (7 rows):\n")
		for _, r := range req.Previous {
			b.WriteString(r + "\n")
		}
		if fb := strings.TrimSpace(req.Feedback); fb != "" {
			fmt.Fprintf(&b, "Change it like this: %s\n", fb)
		}
	}
	return b.String()
}

func parseArt(raw string, width int) (Art, error) {
	js := extractJSON(raw)
	if js == "" {
		return Art{}, errors.New("the AI reply did not contain JSON")
	}
	var rows []string
	var obj struct {
		Rows []string `json:"rows"`
	}
	if err := json.Unmarshal([]byte(js), &obj); err == nil && len(obj.Rows) > 0 {
		rows = obj.Rows
	} else if err := json.Unmarshal([]byte(js), &rows); err != nil {
		return Art{}, errors.New("the AI reply was not the expected {\"rows\": [...]} JSON")
	}
	return normalizeRows(rows, width)
}

// normalizeRows cleans model output into exactly 7 rows of target columns:
// symbols are mapped to digits, narrower pictures are centred and wider ones
// are cropped around their middle.
func normalizeRows(rows []string, target int) (Art, error) {
	if len(rows) != GridDays {
		return Art{}, fmt.Errorf("expected 7 rows but the AI returned %d", len(rows))
	}
	clean := make([][]byte, len(rows))
	width := 0
	for i, r := range rows {
		var b []byte
		for _, ch := range r {
			switch {
			case ch >= '0' && ch <= '4':
				b = append(b, byte(ch))
			case ch == '#' || ch == 'X' || ch == 'x' || ch == '*':
				b = append(b, '4')
			case ch == ',' || ch == '"' || ch == '\'':
				// separators some models add - ignore
			default:
				b = append(b, '0')
			}
		}
		clean[i] = b
		if len(b) > width {
			width = len(b)
		}
	}
	if width == 0 {
		return Art{}, errors.New("the AI returned an empty picture")
	}

	art := Art{Rows: make([]string, len(clean))}
	painted := false
	for i, b := range clean {
		for len(b) < width {
			b = append(b, '0')
		}
		switch {
		case width < target:
			left := (target - width) / 2
			full := bytes.Repeat([]byte{'0'}, target)
			copy(full[left:], b)
			b = full
		case width > target:
			off := (width - target) / 2
			b = b[off : off+target]
		}
		if bytes.ContainsAny(b, "1234") {
			painted = true
		}
		art.Rows[i] = string(b)
	}
	if !painted {
		return Art{}, errors.New("the AI returned a blank picture")
	}
	return art, nil
}

// GenerateArt asks the model to draw req.Prompt on the 7-row grid.
func GenerateArt(ctx context.Context, cfg Config, req ArtRequest) (Art, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return Art{}, errors.New("describe what you want the AI to draw")
	}
	width := clampWidth(req.Width)
	user := buildArtPrompt(req)
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		raw, err := chat(ctx, cfg, artSystemPrompt(width), user, 0.7)
		if err != nil {
			return Art{}, err
		}
		art, err := parseArt(raw, width)
		if err == nil {
			return art, nil
		}
		lastErr = err
		user = buildArtPrompt(req) + "\nYour previous reply was invalid (" + err.Error() + "). Reply again with ONLY the JSON object."
	}
	return Art{}, lastErr
}
