package guardrails

// ScanText checks one in-memory string against the same secretPatterns as
// ScanForSecrets, but a match counts only on token boundaries: the byte before
// the match start and the byte after its end are not [A-Za-z0-9_]. So `sk-`
// plus 20 alphanumerics inside a longer identifier is not a hit, while the same
// text as a standalone token is. It returns at most one Violation{Type:
// "secret", Pattern, Target: field}; the text is never copied into the result.
//
// The boundary rule is a deliberate weakening compared with ScanForSecrets: a
// secret glued to a word character (for example `token_sk-...`) is not
// detected. ScanForSecrets keeps its behavior and guardrails.go is not edited.
func ScanText(field, text string) []Violation {
	for _, re := range secretPatterns {
		pos := 0
		for pos <= len(text) {
			loc := re.FindStringIndex(text[pos:])
			if loc == nil {
				break
			}
			start, end := pos+loc[0], pos+loc[1]
			if boundaryBefore(text, start) && boundaryAfter(text, end) {
				return []Violation{{Type: "secret", Pattern: re.String(), Target: field}}
			}
			// retry from the next byte: a later or shorter match may qualify
			pos = start + 1
		}
	}
	return nil
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func boundaryBefore(s string, i int) bool { return i == 0 || !isWordByte(s[i-1]) }

func boundaryAfter(s string, i int) bool { return i >= len(s) || !isWordByte(s[i]) }
