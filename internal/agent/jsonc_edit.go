package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// maskJSONCInPlace replaces JSONC comments and trailing commas with spaces of equal byte length
// (preserving newlines) so byte offsets from scanning match the original JSONC slice 1:1.
func maskJSONCInPlace(src []byte) []byte {
	masked := make([]byte, len(src))
	copy(masked, src)

	inString := false
	escaped := false
	for i := 0; i < len(masked); i++ {
		ch := masked[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			continue
		}
		if ch == '/' && i+1 < len(masked) {
			if masked[i+1] == '/' {
				masked[i] = ' '
				masked[i+1] = ' '
				i += 2
				for i < len(masked) && masked[i] != '\n' {
					if masked[i] != '\r' {
						masked[i] = ' '
					}
					i++
				}
				continue
			}
			if masked[i+1] == '*' {
				end := bytes.Index(masked[i+2:], []byte("*/"))
				if end == -1 {
					break
				}
				for k := i; k < i+2+end+2; k++ {
					if masked[k] != '\n' && masked[k] != '\r' {
						masked[k] = ' '
					}
				}
				i = i + 2 + end + 1
				continue
			}
		}
	}

	inString = false
	escaped = false
	for i := 0; i < len(masked); i++ {
		ch := masked[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(masked) && (masked[j] == ' ' || masked[j] == '\t' || masked[j] == '\r' || masked[j] == '\n') {
				j++
			}
			if j < len(masked) && (masked[j] == '}' || masked[j] == ']') {
				masked[i] = ' '
			}
		}
	}
	return masked
}

type jsonMemberSpan struct {
	key        string
	keyStart   int
	valStart   int
	valEnd     int
	commaPos  int // comma following this value, or -1
	prevComma int // comma preceding this key, or -1
}

type jsonObjectSpan struct {
	openBrace  int
	closeBrace int
	members    []jsonMemberSpan
}

func skipMaskedWS(b []byte, pos int) int {
	for pos < len(b) && (b[pos] == ' ' || b[pos] == '\t' || b[pos] == '\r' || b[pos] == '\n') {
		pos++
	}
	return pos
}

func scanJSONStringEnd(b []byte, startQuote int) (string, int, error) {
	if startQuote >= len(b) || b[startQuote] != '"' {
		return "", -1, fmt.Errorf("expected '\"' at %d", startQuote)
	}
	escaped := false
	for i := startQuote + 1; i < len(b); i++ {
		ch := b[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if ch == '"' {
			var decoded string
			if err := json.Unmarshal(b[startQuote:i+1], &decoded); err != nil {
				return "", -1, err
			}
			return decoded, i + 1, nil
		}
	}
	return "", -1, fmt.Errorf("unterminated JSON string at %d", startQuote)
}

func scanJSONValueEnd(b []byte, start int) (int, error) {
	start = skipMaskedWS(b, start)
	if start >= len(b) {
		return -1, fmt.Errorf("unexpected EOF scanning value")
	}
	switch b[start] {
	case '"':
		_, end, err := scanJSONStringEnd(b, start)
		return end, err
	case '{', '[':
		openCh := b[start]
		closeCh := byte('}')
		if openCh == '[' {
			closeCh = ']'
		}
		depth := 1
		inStr := false
		esc := false
		for i := start + 1; i < len(b); i++ {
			ch := b[i]
			if inStr {
				if esc {
					esc = false
				} else if ch == '\\' {
					esc = true
				} else if ch == '"' {
					inStr = false
				}
				continue
			}
			if ch == '"' {
				inStr = true
				continue
			}
			if ch == openCh {
				depth++
			} else if ch == closeCh {
				depth--
				if depth == 0 {
					return i + 1, nil
				}
			}
		}
		return -1, fmt.Errorf("unterminated container starting at %d", start)
	default:
		i := start
		for i < len(b) {
			ch := b[i]
			if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == ',' || ch == '}' || ch == ']' {
				break
			}
			i++
		}
		if i == start {
			return -1, fmt.Errorf("invalid token at %d", start)
		}
		return i, nil
	}
}

func parseJSONObjectAt(masked []byte, start int) (jsonObjectSpan, error) {
	pos := skipMaskedWS(masked, start)
	if pos >= len(masked) || masked[pos] != '{' {
		return jsonObjectSpan{}, fmt.Errorf("expected JSON object '{'")
	}
	span := jsonObjectSpan{openBrace: pos}
	pos++
	lastComma := -1
	for {
		pos = skipMaskedWS(masked, pos)
		if pos >= len(masked) {
			return jsonObjectSpan{}, fmt.Errorf("unterminated JSON object")
		}
		if masked[pos] == '}' {
			span.closeBrace = pos
			return span, nil
		}
		if masked[pos] != '"' {
			return jsonObjectSpan{}, fmt.Errorf("expected object key at %d", pos)
		}
		keyStart := pos
		keyName, afterKey, err := scanJSONStringEnd(masked, pos)
		if err != nil {
			return jsonObjectSpan{}, err
		}
		colonPos := skipMaskedWS(masked, afterKey)
		if colonPos >= len(masked) || masked[colonPos] != ':' {
			return jsonObjectSpan{}, fmt.Errorf("expected ':' after key %q", keyName)
		}
		valStart := skipMaskedWS(masked, colonPos+1)
		valEnd, err := scanJSONValueEnd(masked, valStart)
		if err != nil {
			return jsonObjectSpan{}, err
		}

		m := jsonMemberSpan{
			key:       keyName,
			keyStart:  keyStart,
			valStart:  valStart,
			valEnd:    valEnd,
			commaPos:  -1,
			prevComma: lastComma,
		}

		nextPos := skipMaskedWS(masked, valEnd)
		// maskJSONCInPlace strips trailing commas; only real separator commas remain here.
		if nextPos < len(masked) && masked[nextPos] == ',' {
			m.commaPos = nextPos
			lastComma = nextPos
			pos = nextPos + 1
		} else {
			lastComma = -1
			pos = nextPos
		}
		span.members = append(span.members, m)
	}
}

func detectJSONStyle(raw []byte) (indentUnit string, newline string) {
	newline = "\n"
	if bytes.Contains(raw, []byte("\r\n")) {
		newline = "\r\n"
	}
	indentUnit = "  "
	lines := strings.Split(string(raw), "\n")
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" || len(trimmed) == len(line) {
			continue
		}
		ws := line[:len(line)-len(trimmed)]
		if strings.HasPrefix(ws, "\t") {
			return "\t", newline
		}
		if len(ws) > 0 && strings.Trim(ws, " ") == "" {
			return ws, newline
		}
	}
	return indentUnit, newline
}

func lineIndentAt(raw []byte, offset int) string {
	lineStart := offset
	for lineStart > 0 && raw[lineStart-1] != '\n' {
		lineStart--
	}
	i := lineStart
	for i < offset && (raw[i] == ' ' || raw[i] == '\t') {
		i++
	}
	return string(raw[lineStart:i])
}

func formatIndentedJSONValue(val interface{}, baseIndent, indentUnit, newline string) ([]byte, error) {
	b, err := json.MarshalIndent(val, baseIndent, indentUnit)
	if err != nil {
		return nil, err
	}
	if newline == "\r\n" {
		b = bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
	}
	return b, nil
}

// findRawCommaAfterValue finds a comma after valEnd in the unmasked slice, skipping whitespace and comments.
func findRawCommaAfterValue(raw []byte, valEnd, limit int) int {
	if limit > len(raw) {
		limit = len(raw)
	}
	for i := valEnd; i < limit; {
		ch := raw[i]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			i++
			continue
		}
		if ch == '/' && i+1 < limit {
			if raw[i+1] == '/' {
				i += 2
				for i < limit && raw[i] != '\n' {
					i++
				}
				continue
			}
			if raw[i+1] == '*' {
				end := bytes.Index(raw[i+2:limit], []byte("*/"))
				if end == -1 {
					break
				}
				i = i + 2 + end + 2
				continue
			}
		}
		if ch == ',' {
			return i
		}
		break
	}
	return -1
}

// findSafeLineEndAfter returns the index after the first newline outside comments,
// preventing insertions from landing inside a multi-line block comment.
func findSafeLineEndAfter(raw []byte, start, limit int) (int, bool) {
	if limit > len(raw) {
		limit = len(raw)
	}
	for i := start; i < limit; {
		ch := raw[i]
		if ch == '\n' {
			return i + 1, true
		}
		if ch == '/' && i+1 < limit {
			if raw[i+1] == '/' {
				i += 2
				for i < limit && raw[i] != '\n' {
					i++
				}
				continue
			}
			if raw[i+1] == '*' {
				end := bytes.Index(raw[i+2:limit], []byte("*/"))
				if end == -1 {
					return -1, false
				}
				i = i + 2 + end + 2
				continue
			}
		}
		i++
	}
	return -1, false
}

// setJSONCMemberAtObject sets or updates a single key in the target object while preserving comments and indentation.
func setJSONCMemberAtObject(raw []byte, objOffset int, key string, val interface{}) ([]byte, error) {
	masked := maskJSONCInPlace(raw)
	obj, err := parseJSONObjectAt(masked, objOffset)
	if err != nil {
		return nil, err
	}
	indentUnit, nl := detectJSONStyle(raw)

	for _, m := range obj.members {
		if m.key == key {
			memberIndent := lineIndentAt(raw, m.keyStart)
			formattedVal, err := formatIndentedJSONValue(val, memberIndent, indentUnit, nl)
			if err != nil {
				return nil, err
			}
			out := make([]byte, 0, len(raw)-m.valEnd+m.valStart+len(formattedVal))
			out = append(out, raw[:m.valStart]...)
			out = append(out, formattedVal...)
			out = append(out, raw[m.valEnd:]...)
			return out, nil
		}
	}

	keyBytes, _ := json.Marshal(key)
	objIndent := lineIndentAt(raw, obj.openBrace)
	memberIndent := objIndent + indentUnit
	if len(obj.members) > 0 {
		memberIndent = lineIndentAt(raw, obj.members[len(obj.members)-1].keyStart)
	}
	formattedVal, err := formatIndentedJSONValue(val, memberIndent, indentUnit, nl)
	if err != nil {
		return nil, err
	}
	entryBytes := fmt.Sprintf("%s%s: %s", memberIndent, string(keyBytes), string(formattedVal))

	if len(obj.members) == 0 {
		inner := raw[obj.openBrace+1 : obj.closeBrace]
		if len(bytes.TrimSpace(inner)) == 0 {
			replacement := fmt.Sprintf("{%s%s%s%s}", nl, entryBytes, nl, objIndent)
			out := make([]byte, 0, len(raw)+len(replacement))
			out = append(out, raw[:obj.openBrace]...)
			out = append(out, []byte(replacement)...)
			out = append(out, raw[obj.closeBrace+1:]...)
			return out, nil
		}
		// Empty object with comments: insert a new line before the closing brace.
		insertPos := obj.closeBrace
		for insertPos > obj.openBrace+1 && (raw[insertPos-1] == ' ' || raw[insertPos-1] == '\t') {
			insertPos--
		}
		insertion := entryBytes + nl + objIndent
		if insertPos > obj.openBrace+1 && raw[insertPos-1] != '\n' {
			insertion = nl + insertion
		}
		out := make([]byte, 0, len(raw)+len(insertion))
		out = append(out, raw[:insertPos]...)
		out = append(out, []byte(insertion)...)
		out = append(out, raw[obj.closeBrace:]...)
		return out, nil
	}

	last := obj.members[len(obj.members)-1]
	rawTrailingComma := findRawCommaAfterValue(raw, last.valEnd, obj.closeBrace)
	if rawTrailingComma != -1 {
		// Preserve trailing-comma style by inserting after the existing trailing comma and its line/comments.
		if insertAt, ok := findSafeLineEndAfter(raw, rawTrailingComma+1, obj.closeBrace); ok {
			insertion := entryBytes + "," + nl
			out := make([]byte, 0, len(raw)+len(insertion))
			out = append(out, raw[:insertAt]...)
			out = append(out, []byte(insertion)...)
			out = append(out, raw[insertAt:]...)
			return out, nil
		}
		insertion := nl + entryBytes
		out := make([]byte, 0, len(raw)+len(insertion))
		out = append(out, raw[:rawTrailingComma+1]...)
		out = append(out, []byte(insertion)...)
		out = append(out, raw[rawTrailingComma+1:]...)
		return out, nil
	}

	// Add a comma at last.valEnd and insert the new entry after any trailing comments on that line.
	if afterLine, ok := findSafeLineEndAfter(raw, last.valEnd, obj.closeBrace); ok {
		out := make([]byte, 0, len(raw)+len(entryBytes)+4)
		out = append(out, raw[:last.valEnd]...)
		out = append(out, ',')
		out = append(out, raw[last.valEnd:afterLine]...)
		out = append(out, []byte(entryBytes+nl)...)
		out = append(out, raw[afterLine:]...)
		return out, nil
	}

	// Compact single-line object: insert inline.
	inlineVal, err := json.Marshal(val)
	if err != nil {
		return nil, err
	}
	inlineEntry := fmt.Sprintf(", %s: %s", string(keyBytes), string(inlineVal))
	out := make([]byte, 0, len(raw)+len(inlineEntry))
	out = append(out, raw[:last.valEnd]...)
	out = append(out, []byte(inlineEntry)...)
	out = append(out, raw[last.valEnd:]...)
	return out, nil
}

// deleteJSONCMemberAtObject removes a single key from the target object while keeping surrounding commas and formatting valid.
func deleteJSONCMemberAtObject(raw []byte, objOffset int, key string) ([]byte, error) {
	masked := maskJSONCInPlace(raw)
	obj, err := parseJSONObjectAt(masked, objOffset)
	if err != nil {
		return nil, err
	}

	targetIdx := -1
	for idx, m := range obj.members {
		if m.key == key {
			targetIdx = idx
			break
		}
	}
	if targetIdx == -1 {
		return raw, nil
	}

	m := obj.members[targetIdx]

	if len(obj.members) == 1 {
		cutStart, cutEnd := expandMemberLineBounds(raw, obj.openBrace+1, obj.closeBrace, m.keyStart, m.valEnd)
		out := make([]byte, 0, len(raw)-(cutEnd-cutStart))
		out = append(out, raw[:cutStart]...)
		out = append(out, raw[cutEnd:]...)
		return out, nil
	}

	if m.commaPos != -1 {
		cutStart, cutEnd := expandMemberLineBounds(raw, obj.openBrace+1, obj.members[targetIdx+1].keyStart, m.keyStart, m.commaPos+1)
		out := make([]byte, 0, len(raw)-(cutEnd-cutStart))
		out = append(out, raw[:cutStart]...)
		out = append(out, raw[cutEnd:]...)
		return out, nil
	}

	// Last member: remove the preceding separator comma unless trailing-comma style is used.
	rawTrail := findRawCommaAfterValue(raw, m.valEnd, obj.closeBrace)
	cutStart, cutEnd := expandMemberLineBounds(raw, obj.members[targetIdx-1].valEnd, obj.closeBrace, m.keyStart, maxInt(m.valEnd, rawTrail+1))
	if rawTrail != -1 {
		out := make([]byte, 0, len(raw)-(cutEnd-cutStart))
		out = append(out, raw[:cutStart]...)
		out = append(out, raw[cutEnd:]...)
		return out, nil
	}
	if m.prevComma != -1 && m.prevComma < cutStart {
		out := make([]byte, 0, len(raw)-(cutEnd-cutStart)-1)
		out = append(out, raw[:m.prevComma]...)
		out = append(out, raw[m.prevComma+1:cutStart]...)
		out = append(out, raw[cutEnd:]...)
		return out, nil
	}

	out := make([]byte, 0, len(raw)-(cutEnd-cutStart))
	out = append(out, raw[:cutStart]...)
	out = append(out, raw[cutEnd:]...)
	return out, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// expandMemberLineBounds widens the cut range to remove the full line when the deleted member is alone on it.
func expandMemberLineBounds(raw []byte, minBound, maxBound, start, end int) (int, int) {
	lineStart := start
	for lineStart > minBound && (raw[lineStart-1] == ' ' || raw[lineStart-1] == '\t') {
		lineStart--
	}
	isStartOfLine := lineStart == minBound || raw[lineStart-1] == '\n'

	lineEnd := end
	i := end
	for i < maxBound && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == ',') {
		i++
	}
	if i+1 < maxBound && raw[i] == '/' && raw[i+1] == '/' {
		for i < maxBound && raw[i] != '\n' {
			i++
		}
	}
	if isStartOfLine {
		if i < maxBound && raw[i] == '\r' && i+1 < maxBound && raw[i+1] == '\n' {
			lineEnd = i + 2
			return lineStart, lineEnd
		}
		if i < maxBound && raw[i] == '\n' {
			lineEnd = i + 1
			return lineStart, lineEnd
		}
	}
	return start, i
}

func findNestedObjectOffset(raw []byte, path ...string) (int, bool, error) {
	masked := maskJSONCInPlace(raw)
	curOffset := 0
	for _, seg := range path {
		obj, err := parseJSONObjectAt(masked, curOffset)
		if err != nil {
			return -1, false, err
		}
		found := false
		for _, m := range obj.members {
			if m.key == seg {
				vPos := skipMaskedWS(masked, m.valStart)
				if vPos < len(masked) && masked[vPos] == '{' {
					curOffset = vPos
					found = true
					break
				}
				return -1, false, fmt.Errorf("field %q is not a JSON object", seg)
			}
		}
		if !found {
			return -1, false, nil
		}
	}
	return curOffset, true, nil
}

// setJSONCPath sets a value at path in a JSONC document while preserving comments and UTF-8 BOM.
func setJSONCPath(raw []byte, val interface{}, path ...string) ([]byte, error) {
	if len(path) == 0 {
		return raw, nil
	}
	body, hasBOM := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		body = []byte("{}\n")
	} else {
		// Initialize comment-only or null documents to an empty object while keeping leading comments.
		maskedCheck := maskJSONCInPlace(body)
		pCheck := skipMaskedWS(maskedCheck, 0)
		if pCheck >= len(maskedCheck) {
			body = append(bytes.TrimRight(body, " \t\r\n"), []byte("\n{}\n")...)
		} else if bytes.HasPrefix(maskedCheck[pCheck:], []byte("null")) {
			endNull := pCheck + 4
			rebuilt := make([]byte, 0, len(body))
			rebuilt = append(rebuilt, body[:pCheck]...)
			rebuilt = append(rebuilt, '{', '}')
			rebuilt = append(rebuilt, body[endNull:]...)
			body = rebuilt
		}
	}

	for depth := 0; depth < len(path)-1; depth++ {
		parentPath := path[:depth]
		childKey := path[depth]
		parentOff, exists, err := findNestedObjectOffset(body, parentPath...)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, fmt.Errorf("parent path %v missing", parentPath)
		}
		_, childExists, childErr := findNestedObjectOffset(body, path[:depth+1]...)
		if childErr != nil {
			// Replace non-object or null child with an empty object.
			body, err = setJSONCMemberAtObject(body, parentOff, childKey, map[string]interface{}{})
			if err != nil {
				return nil, err
			}
		} else if !childExists {
			body, err = setJSONCMemberAtObject(body, parentOff, childKey, map[string]interface{}{})
			if err != nil {
				return nil, err
			}
		}
	}

	targetObjOff, exists, err := findNestedObjectOffset(body, path[:len(path)-1]...)
	if err != nil || !exists {
		return nil, fmt.Errorf("failed to resolve parent object for %v: %v", path, err)
	}
	updated, err := setJSONCMemberAtObject(body, targetObjOff, path[len(path)-1], val)
	if err != nil {
		return nil, err
	}

	var check map[string]interface{}
	if vErr := unmarshalJSONC(updated, &check); vErr != nil {
		return nil, fmt.Errorf("surgical JSONC patch validation failed: %w", vErr)
	}
	return prependBOMIfNeeded(updated, hasBOM), nil
}

// deleteJSONCPath deletes a key at path in a JSONC document while preserving comments and UTF-8 BOM.
func deleteJSONCPath(raw []byte, path ...string) ([]byte, error) {
	if len(path) == 0 {
		return raw, nil
	}
	body, hasBOM := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		return raw, nil
	}
	targetObjOff, exists, err := findNestedObjectOffset(body, path[:len(path)-1]...)
	if err != nil || !exists {
		return raw, nil
	}
	updated, err := deleteJSONCMemberAtObject(body, targetObjOff, path[len(path)-1])
	if err != nil {
		return nil, err
	}
	var check map[string]interface{}
	if vErr := unmarshalJSONC(updated, &check); vErr != nil {
		return nil, fmt.Errorf("surgical JSONC delete validation failed: %w", vErr)
	}
	return prependBOMIfNeeded(updated, hasBOM), nil
}

func isJSONObjectEmpty(raw []byte, path ...string) bool {
	body, _ := splitUTF8BOM(raw)
	masked := maskJSONCInPlace(body)
	off, exists, err := findNestedObjectOffset(body, path...)
	if err != nil {
		return false
	}
	if !exists {
		return true
	}
	obj, err := parseJSONObjectAt(masked, off)
	if err != nil {
		return false
	}
	return len(obj.members) == 0
}
