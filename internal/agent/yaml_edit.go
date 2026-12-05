package agent

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type hermesModelConfig struct {
	HasModelSection bool
	IsScalar        bool
	ScalarValue     string
	Default         string
	HasDefault      bool
	Provider        string
	HasProvider     bool
	BaseURL         string
	HasBaseURL      bool
	APIMode         string
	HasAPIMode      bool
	CustomKeys      []string
}

func detectYAMLNewline(body []byte) string {
	if bytes.Contains(body, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func splitYAMLLines(body []byte) []string {
	s := strings.ReplaceAll(string(body), "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func leadingIndentLen(line string) int {
	i := 0
	for i < len(line) && line[i] == ' ' {
		i++
	}
	return i
}

// stripYAMLInlineComment removes a trailing `# ...` comment outside quotes.
// In YAML, `#` starts a comment only at index 0 or when preceded by whitespace.
func stripYAMLInlineComment(s string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if ch == '"' {
			inDouble = true
			continue
		}
		if ch == '\'' {
			inSingle = true
			continue
		}
		if ch == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimRight(s[:i], " \t")
		}
	}
	return strings.TrimRight(s, " \t")
}

// splitYAMLKeyValue parses a YAML mapping line (`key: value` or `key:`) after comment stripping.
func splitYAMLKeyValue(trimmed string) (key string, rawVal string, ok bool) {
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
		return "", "", false
	}
	inSingle := false
	inDouble := false
	escaped := false
	colonIdx := -1
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				if i+1 < len(trimmed) && trimmed[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if ch == '"' {
			inDouble = true
			continue
		}
		if ch == '\'' {
			inSingle = true
			continue
		}
		if ch == ':' {
			if i+1 == len(trimmed) || trimmed[i+1] == ' ' || trimmed[i+1] == '\t' {
				colonIdx = i
				break
			}
		}
	}
	if colonIdx <= 0 {
		return "", "", false
	}
	rawKey := strings.TrimSpace(trimmed[:colonIdx])
	rawKey = unquoteYAMLScalar(rawKey)
	if rawKey == "" {
		return "", "", false
	}
	rest := ""
	if colonIdx+1 < len(trimmed) {
		rest = strings.TrimSpace(trimmed[colonIdx+1:])
	}
	rest = stripYAMLInlineComment(rest)
	return rawKey, rest, true
}

func isYAMLBlockScalarHeader(rawVal string) bool {
	if rawVal == "" {
		return false
	}
	first := rawVal[0]
	if first != '|' && first != '>' {
		return false
	}
	for i := 1; i < len(rawVal); i++ {
		c := rawVal[i]
		if c != '+' && c != '-' && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func unquoteYAMLScalar(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "null" || s == "~" {
		return ""
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		inner := s[1 : len(s)-1]
		return strings.ReplaceAll(inner, "''", "'")
	}
	return s
}

func formatYAMLScalar(v string) string {
	if v == "" {
		return `""`
	}
	needsQuote := false
	if strings.TrimSpace(v) != v {
		needsQuote = true
	}
	if strings.ContainsAny(v, "\n\r\t\"'#") || strings.Contains(v, ": ") || strings.HasSuffix(v, ":") {
		needsQuote = true
	}
	if !needsQuote {
		switch v[0] {
		case '-', '?', ':', ',', '[', ']', '{', '}', '&', '*', '!', '|', '>', '%', '@', '`':
			needsQuote = true
		}
	}
	if !needsQuote {
		switch strings.ToLower(v) {
		case "true", "false", "yes", "no", "on", "off", "null", "~":
			needsQuote = true
		}
	}
	if !needsQuote {
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			needsQuote = true
		}
	}
	if needsQuote {
		return strconv.Quote(v)
	}
	return v
}

func scanYAMLLineSyntax(s string, flowSquare, flowBrace *int) error {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inDouble {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		if ch == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			break
		}
		switch ch {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[':
			*flowSquare++
		case ']':
			*flowSquare--
			if *flowSquare < 0 {
				return fmt.Errorf("unexpected ']' in YAML")
			}
		case '{':
			*flowBrace++
		case '}':
			*flowBrace--
			if *flowBrace < 0 {
				return fmt.Errorf("unexpected '}' in YAML")
			}
		}
	}
	if inDouble || inSingle {
		return fmt.Errorf("unterminated quoted string in YAML")
	}
	return nil
}

// validateSimpleYAMLIndentation checks Hermes YAML structural hygiene (rejects tab indentation,
// unbalanced quotes/brackets, malformed top-level lines, and broken syntax inside the `model:` block).
func validateSimpleYAMLIndentation(raw []byte) error {
	body, _ := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	lines := splitYAMLLines(body)

	inBlockScalar := false
	blockScalarParentIndent := -1
	inModelBlock := false
	modelChildIndent := -1
	flowSquare := 0
	flowBrace := 0

	for idx, line := range lines {
		lineNo := idx + 1
		// Reject tabs in leading whitespace
		wsEnd := 0
		for wsEnd < len(line) && (line[wsEnd] == ' ' || line[wsEnd] == '\t') {
			if line[wsEnd] == '\t' {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || strings.HasPrefix(trimmed, "#") {
					if !inBlockScalar {
						return fmt.Errorf("line %d: YAML indentation cannot contain tabs", lineNo)
					}
				} else {
					return fmt.Errorf("line %d: YAML indentation cannot contain tabs", lineNo)
				}
			}
			wsEnd++
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		indent := leadingIndentLen(line)
		if inBlockScalar {
			if indent > blockScalarParentIndent {
				continue
			}
			inBlockScalar = false
			blockScalarParentIndent = -1
		}

		if err := scanYAMLLineSyntax(trimmed, &flowSquare, &flowBrace); err != nil {
			return fmt.Errorf("line %d: %w", lineNo, err)
		}
		if flowSquare > 0 || flowBrace > 0 {
			continue
		}

		if indent == 0 {
			inModelBlock = false
			modelChildIndent = -1
			if trimmed == "---" || trimmed == "..." {
				continue
			}
			k, rawVal, ok := splitYAMLKeyValue(trimmed)
			if !ok {
				return fmt.Errorf("line %d: invalid top-level YAML syntax (expected 'key: value')", lineNo)
			}
			if isYAMLBlockScalarHeader(rawVal) {
				inBlockScalar = true
				blockScalarParentIndent = indent
				continue
			}
			if k == "model" && rawVal == "" {
				inModelBlock = true
			}
			continue
		}

		if inModelBlock {
			if modelChildIndent == -1 {
				modelChildIndent = indent
			} else if indent < modelChildIndent {
				return fmt.Errorf("line %d: inconsistent indentation inside model block", lineNo)
			}
			if indent == modelChildIndent {
				_, rawVal, ok := splitYAMLKeyValue(trimmed)
				if !ok {
					return fmt.Errorf("line %d: invalid entry inside model block (expected 'key: value')", lineNo)
				}
				if isYAMLBlockScalarHeader(rawVal) {
					inBlockScalar = true
					blockScalarParentIndent = indent
				}
			} else {
				// Nested content under a child of `model:`
				if _, rawVal, ok := splitYAMLKeyValue(trimmed); ok && isYAMLBlockScalarHeader(rawVal) {
					inBlockScalar = true
					blockScalarParentIndent = indent
				}
			}
			continue
		}

		if _, rawVal, ok := splitYAMLKeyValue(trimmed); ok && isYAMLBlockScalarHeader(rawVal) {
			inBlockScalar = true
			blockScalarParentIndent = indent
		}
	}

	if flowSquare != 0 || flowBrace != 0 {
		return fmt.Errorf("unclosed '[' or '{' in YAML")
	}
	return nil
}

type hermesModelSectionSpan struct {
	found         bool
	headerIdx     int
	endIdx        int // exclusive index of next indent==0 non-comment/non-blank line (or len(lines))
	lastChildIdx  int // index of last non-blank, non-comment line inside model block (or headerIdx)
	isScalar      bool
	scalarRaw     string
	childIndent   string
	childIndentLn int
}

func findHermesModelSection(lines []string) hermesModelSectionSpan {
	span := hermesModelSectionSpan{
		headerIdx:    -1,
		endIdx:       len(lines),
		lastChildIdx: -1,
		childIndent:  "  ",
	}

	inBlockScalar := false
	blockScalarParentIndent := -1
	flowSquare := 0
	flowBrace := 0

	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := leadingIndentLen(line)
		if inBlockScalar {
			if indent > blockScalarParentIndent {
				continue
			}
			inBlockScalar = false
			blockScalarParentIndent = -1
		}

		prevFlow := flowSquare > 0 || flowBrace > 0
		_ = scanYAMLLineSyntax(trimmed, &flowSquare, &flowBrace)
		if prevFlow {
			continue
		}

		if indent == 0 {
			if span.found {
				span.endIdx = idx
				break
			}
			if trimmed == "---" || trimmed == "..." {
				continue
			}
			k, rawVal, ok := splitYAMLKeyValue(trimmed)
			if ok && k == "model" {
				span.found = true
				span.headerIdx = idx
				span.lastChildIdx = idx
				if rawVal != "" && rawVal != "{}" {
					span.isScalar = true
					span.scalarRaw = rawVal
					span.endIdx = idx + 1
					break
				}
				if rawVal == "{}" {
					span.isScalar = false
					span.scalarRaw = "{}"
				}
				continue
			}
			if ok && isYAMLBlockScalarHeader(rawVal) {
				inBlockScalar = true
				blockScalarParentIndent = indent
			}
			continue
		}

		if span.found {
			span.lastChildIdx = idx
			if span.childIndentLn == 0 {
				span.childIndentLn = indent
				span.childIndent = line[:indent]
			}
			if _, rawVal, ok := splitYAMLKeyValue(trimmed); ok && isYAMLBlockScalarHeader(rawVal) {
				inBlockScalar = true
				blockScalarParentIndent = indent
			}
		} else if _, rawVal, ok := splitYAMLKeyValue(trimmed); ok && isYAMLBlockScalarHeader(rawVal) {
			inBlockScalar = true
			blockScalarParentIndent = indent
		}
	}

	return span
}

func parseHermesModelYAML(raw []byte) (hermesModelConfig, error) {
	if err := validateSimpleYAMLIndentation(raw); err != nil {
		return hermesModelConfig{}, err
	}
	body, _ := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		return hermesModelConfig{}, nil
	}
	lines := splitYAMLLines(body)
	span := findHermesModelSection(lines)
	if !span.found {
		return hermesModelConfig{}, nil
	}
	cfg := hermesModelConfig{
		HasModelSection: true,
	}
	if span.isScalar {
		cfg.IsScalar = true
		cfg.ScalarValue = unquoteYAMLScalar(span.scalarRaw)
		return cfg, nil
	}
	if span.childIndentLn == 0 {
		return cfg, nil
	}
	for i := span.headerIdx + 1; i < span.endIdx; i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if leadingIndentLen(line) != span.childIndentLn {
			continue
		}
		k, rawVal, ok := splitYAMLKeyValue(trimmed)
		if !ok {
			continue
		}
		val := unquoteYAMLScalar(rawVal)
		switch k {
		case "default":
			cfg.HasDefault = true
			cfg.Default = val
		case "provider":
			cfg.HasProvider = true
			cfg.Provider = val
		case "base_url":
			cfg.HasBaseURL = true
			cfg.BaseURL = val
		case "api_mode":
			cfg.HasAPIMode = true
			cfg.APIMode = val
		default:
			cfg.CustomKeys = append(cfg.CustomKeys, k)
		}
	}
	return cfg, nil
}

func orderedHermesUpdateKeys(updates map[string]string) []string {
	preferred := []string{"default", "provider", "base_url", "api_mode"}
	seen := make(map[string]bool, len(preferred))
	var out []string
	for _, k := range preferred {
		if _, ok := updates[k]; ok {
			out = append(out, k)
			seen[k] = true
		}
	}
	var extras []string
	for k := range updates {
		if !seen[k] {
			extras = append(extras, k)
		}
	}
	sort.Strings(extras)
	return append(out, extras...)
}

// patchHermesModelYAML updates or initializes the top-level `model:` mapping section losslessly,
// upgrading scalar `model: ""` / `model: "..."` when needed while preserving all comments, blank
// lines, indentation, and other top-level sections untouched.
func patchHermesModelYAML(raw []byte, updates map[string]string) ([]byte, error) {
	if err := validateSimpleYAMLIndentation(raw); err != nil {
		return nil, err
	}
	body, hasBOM := splitUTF8BOM(raw)
	nl := detectYAMLNewline(body)

	orderedKeys := orderedHermesUpdateKeys(updates)
	if len(orderedKeys) == 0 {
		return raw, nil
	}

	if len(bytes.TrimSpace(body)) == 0 {
		var outLines []string
		outLines = append(outLines, "model:")
		for _, k := range orderedKeys {
			outLines = append(outLines, "  "+k+": "+formatYAMLScalar(updates[k]))
		}
		res := []byte(strings.Join(outLines, nl) + nl)
		if err := validateSimpleYAMLIndentation(res); err != nil {
			return nil, err
		}
		return prependBOMIfNeeded(res, hasBOM), nil
	}

	lines := splitYAMLLines(body)
	span := findHermesModelSection(lines)

	var outLines []string
	if !span.found {
		outLines = append(outLines, lines...)
		if len(outLines) > 0 && strings.TrimSpace(outLines[len(outLines)-1]) != "" {
			outLines = append(outLines, "")
		}
		outLines = append(outLines, "model:")
		for _, k := range orderedKeys {
			outLines = append(outLines, "  "+k+": "+formatYAMLScalar(updates[k]))
		}
	} else if span.isScalar || span.scalarRaw == "{}" {
		outLines = append(outLines, lines[:span.headerIdx]...)
		outLines = append(outLines, "model:")
		for _, k := range orderedKeys {
			outLines = append(outLines, "  "+k+": "+formatYAMLScalar(updates[k]))
		}
		outLines = append(outLines, lines[span.headerIdx+1:]...)
	} else {
		childIndent := span.childIndent
		if childIndent == "" {
			childIndent = "  "
		}
		seen := make(map[string]bool, len(updates))
		outLines = append(outLines, lines[:span.headerIdx+1]...)

		i := span.headerIdx + 1
		insertPosInOut := len(outLines)
		for i < span.endIdx {
			line := lines[i]
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				outLines = append(outLines, line)
				if i <= span.lastChildIdx && strings.HasPrefix(trimmed, "#") {
					insertPosInOut = len(outLines)
				}
				i++
				continue
			}
			indent := leadingIndentLen(line)
			if span.childIndentLn > 0 && indent == span.childIndentLn {
				if k, _, ok := splitYAMLKeyValue(trimmed); ok {
					if newVal, hasUpdate := updates[k]; hasUpdate {
						// Skip any deeper sub-lines that previously belonged to this key
						j := i + 1
						for j < span.endIdx {
							nt := strings.TrimSpace(lines[j])
							if nt == "" || strings.HasPrefix(nt, "#") {
								j++
								continue
							}
							if leadingIndentLen(lines[j]) > span.childIndentLn {
								j++
								continue
							}
							break
						}
						if !seen[k] {
							outLines = append(outLines, childIndent+k+": "+formatYAMLScalar(newVal))
							seen[k] = true
						}
						insertPosInOut = len(outLines)
						i = j
						continue
					}
				}
			}
			outLines = append(outLines, line)
			insertPosInOut = len(outLines)
			i++
		}

		var missing []string
		for _, k := range orderedKeys {
			if !seen[k] {
				missing = append(missing, childIndent+k+": "+formatYAMLScalar(updates[k]))
			}
		}
		if len(missing) > 0 {
			rebuilt := make([]string, 0, len(outLines)+len(missing)+len(lines)-span.endIdx)
			rebuilt = append(rebuilt, outLines[:insertPosInOut]...)
			rebuilt = append(rebuilt, missing...)
			rebuilt = append(rebuilt, outLines[insertPosInOut:]...)
			outLines = rebuilt
		}
		outLines = append(outLines, lines[span.endIdx:]...)
	}

	res := []byte(strings.Join(outLines, nl) + nl)
	if err := validateSimpleYAMLIndentation(res); err != nil {
		return nil, err
	}
	return prependBOMIfNeeded(res, hasBOM), nil
}

// removeHermesModelKeysYAML removes specified keys from the top-level `model:` mapping block,
// optionally deleting the empty `model:` section if no non-blank/non-comment child entries remain.
func removeHermesModelKeysYAML(raw []byte, keys []string, removeEmptySection bool) ([]byte, error) {
	if err := validateSimpleYAMLIndentation(raw); err != nil {
		return nil, err
	}
	body, hasBOM := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		return raw, nil
	}
	nl := detectYAMLNewline(body)
	lines := splitYAMLLines(body)
	span := findHermesModelSection(lines)
	if !span.found || span.isScalar {
		return raw, nil
	}

	removeSet := make(map[string]bool, len(keys))
	for _, k := range keys {
		removeSet[k] = true
	}

	var keptSection []string
	hasRemainingChild := false
	for i := span.headerIdx + 1; i < span.endIdx; {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			keptSection = append(keptSection, line)
			i++
			continue
		}
		indent := leadingIndentLen(line)
		if span.childIndentLn > 0 && indent == span.childIndentLn {
			if k, _, ok := splitYAMLKeyValue(trimmed); ok && removeSet[k] {
				j := i + 1
				for j < span.endIdx {
					nt := strings.TrimSpace(lines[j])
					if nt == "" || strings.HasPrefix(nt, "#") {
						break
					}
					if leadingIndentLen(lines[j]) > span.childIndentLn {
						j++
						continue
					}
					break
				}
				i = j
				continue
			}
		}
		hasRemainingChild = true
		keptSection = append(keptSection, line)
		i++
	}

	var outLines []string
	outLines = append(outLines, lines[:span.headerIdx]...)
	if hasRemainingChild || !removeEmptySection {
		outLines = append(outLines, lines[span.headerIdx])
		outLines = append(outLines, keptSection...)
		outLines = append(outLines, lines[span.endIdx:]...)
	} else {
		// Section removed: collapse extra blank lines at the seam
		after := lines[span.endIdx:]
		for len(outLines) > 0 && strings.TrimSpace(outLines[len(outLines)-1]) == "" &&
			len(after) > 0 && strings.TrimSpace(after[0]) == "" {
			outLines = outLines[:len(outLines)-1]
		}
		outLines = append(outLines, after...)
	}

	// Trim leading blank lines if the removed section was at the top
	for len(outLines) > 0 && strings.TrimSpace(outLines[0]) == "" {
		outLines = outLines[1:]
	}
	if len(outLines) == 0 {
		return nil, nil
	}
	res := []byte(strings.Join(outLines, nl) + nl)
	if err := validateSimpleYAMLIndentation(res); err != nil {
		return nil, err
	}
	return prependBOMIfNeeded(res, hasBOM), nil
}

// setHermesModelScalarYAML replaces the top-level `model:` section with a scalar line `model: <val>`,
// used during surgical rollback when the user's original config had `model: ""` or `model: "..."`.
func setHermesModelScalarYAML(raw []byte, scalarVal string) ([]byte, error) {
	if err := validateSimpleYAMLIndentation(raw); err != nil {
		return nil, err
	}
	body, hasBOM := splitUTF8BOM(raw)
	nl := detectYAMLNewline(body)
	if len(bytes.TrimSpace(body)) == 0 {
		res := []byte("model: " + formatYAMLScalar(scalarVal) + nl)
		return prependBOMIfNeeded(res, hasBOM), nil
	}
	lines := splitYAMLLines(body)
	span := findHermesModelSection(lines)
	scalarLine := "model: " + formatYAMLScalar(scalarVal)

	var outLines []string
	if !span.found {
		outLines = append(outLines, lines...)
		if len(outLines) > 0 && strings.TrimSpace(outLines[len(outLines)-1]) != "" {
			outLines = append(outLines, "")
		}
		outLines = append(outLines, scalarLine)
	} else {
		outLines = append(outLines, lines[:span.headerIdx]...)
		outLines = append(outLines, scalarLine)
		// Preserve trailing blank lines between model section and next section
		trailingStart := span.lastChildIdx + 1
		if trailingStart < span.endIdx {
			outLines = append(outLines, lines[trailingStart:span.endIdx]...)
		}
		outLines = append(outLines, lines[span.endIdx:]...)
	}
	res := []byte(strings.Join(outLines, nl) + nl)
	if err := validateSimpleYAMLIndentation(res); err != nil {
		return nil, err
	}
	return prependBOMIfNeeded(res, hasBOM), nil
}
