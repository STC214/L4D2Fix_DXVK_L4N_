//go:build windows

package main

import (
	"fmt"
	"strconv"
	"strings"
)

type vdfToken struct {
	value      string
	start, end int
	brace      bool
}
type vdfNode struct {
	key, value vdfToken
	children   []vdfNode
	close      int
	block      bool
}

// Keep byte offsets so edits preserve every unrelated field and comment.
func parseVDF(text string) ([]vdfNode, error) {
	var tokens []vdfToken
	for i := 0; i < len(text); {
		if strings.ContainsRune(" \t\r\n", rune(text[i])) {
			i++
			continue
		}
		if i+1 < len(text) && text[i:i+2] == "//" {
			for i < len(text) && text[i] != '\n' {
				i++
			}
			continue
		}
		if i == 0 && strings.HasPrefix(text, "\xef\xbb\xbf") {
			i += 3
			continue
		}
		start := i
		if text[i] == '{' || text[i] == '}' {
			tokens = append(tokens, vdfToken{string(text[i]), i, i + 1, true})
			i++
			continue
		}
		if text[i] == '"' {
			i++
			var b strings.Builder
			closed := false
			for i < len(text) {
				if text[i] == '"' {
					i++
					closed = true
					break
				}
				if text[i] == '\\' && i+1 < len(text) && (text[i+1] == '"' || text[i+1] == '\\') {
					i++
				}
				b.WriteByte(text[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("VDF unterminated string at %d", start)
			}
			tokens = append(tokens, vdfToken{b.String(), start, i, false})
			continue
		}
		for i < len(text) && !strings.ContainsRune(" \t\r\n{}\"", rune(text[i])) {
			i++
		}
		if i == start {
			return nil, fmt.Errorf("VDF invalid token at %d", i)
		}
		tokens = append(tokens, vdfToken{text[start:i], start, i, false})
	}
	pos := 0
	var parse func(int, bool) ([]vdfNode, int, error)
	parse = func(depth int, nested bool) ([]vdfNode, int, error) {
		if depth > 128 {
			return nil, 0, fmt.Errorf("VDF nesting exceeds 128")
		}
		var nodes []vdfNode
		for pos < len(tokens) {
			if tokens[pos].value == "}" && tokens[pos].brace {
				if !nested {
					return nil, 0, fmt.Errorf("VDF unexpected closing brace")
				}
				close := tokens[pos].start
				pos++
				return nodes, close, nil
			}
			key := tokens[pos]
			pos++
			if key.brace || pos == len(tokens) {
				return nil, 0, fmt.Errorf("VDF missing value for %q", key.value)
			}
			value := tokens[pos]
			pos++
			node := vdfNode{key: key, value: value}
			if value.brace {
				if value.value != "{" {
					return nil, 0, fmt.Errorf("VDF missing value for %q", key.value)
				}
				node.block = true
				var err error
				node.children, node.close, err = parse(depth+1, true)
				if err != nil {
					return nil, 0, err
				}
			}
			nodes = append(nodes, node)
		}
		if nested {
			return nil, 0, fmt.Errorf("VDF unclosed block")
		}
		return nodes, len(text), nil
	}
	nodes, _, err := parse(0, false)
	return nodes, err
}

func steamLaunchNodes(text string) (apps vdfNode, game, field *vdfNode, err error) {
	nodes, err := parseVDF(text)
	if err != nil {
		return apps, nil, nil, err
	}
	apps, err = steamLaunchAppsBlock(nodes)
	if err != nil {
		return apps, nil, nil, err
	}
	for i := range apps.children {
		n := &apps.children[i]
		if n.key.value == "550" {
			if game != nil || !n.block {
				return apps, nil, nil, fmt.Errorf("duplicate or invalid AppID 550")
			}
			game = n
		}
	}
	if game == nil {
		return apps, nil, nil, nil
	}
	for i := range game.children {
		n := &game.children[i]
		if strings.EqualFold(n.key.value, "LaunchOptions") {
			if field != nil || n.block {
				return apps, nil, nil, fmt.Errorf("duplicate or invalid LaunchOptions")
			}
			field = n
		}
	}
	return apps, game, field, nil
}

func setAppLaunchOptionsInText(text, options string) (string, error) {
	apps, game, field, err := steamLaunchNodes(text)
	if err != nil {
		return "", err
	}
	escaped := strconv.Quote(options)
	if game == nil {
		insert := "\r\n\t\t\t\t\t\"550\"\r\n\t\t\t\t\t{\r\n\t\t\t\t\t\t\"LaunchOptions\"\t" + escaped + "\r\n\t\t\t\t\t}\r\n"
		return text[:apps.close] + insert + text[apps.close:], nil
	}
	if field != nil {
		return text[:field.value.start] + escaped + text[field.value.end:], nil
	}
	return text[:game.close] + "\r\n\t\t\t\t\t\t\"LaunchOptions\"\t" + escaped + "\r\n" + text[game.close:], nil
}

func restoreSteamLaunchText(original, current, installed string) (string, error) {
	_, _, field, err := steamLaunchNodes(current)
	if err != nil {
		return "", err
	}
	if field == nil || field.value.value != installed {
		return current, nil // A later user edit (or removal) is not ours.
	}
	_, _, oldField, err := steamLaunchNodes(original)
	if err != nil {
		return "", err
	}
	if generated, err := setAppLaunchOptionsInText(original, installed); err == nil && generated == current {
		return original, nil
	}
	if oldField == nil {
		return current[:field.key.start] + current[field.key.end:field.value.start] + current[field.value.end:], nil
	}
	return current[:field.value.start] + original[oldField.value.start:oldField.value.end] + current[field.value.end:], nil
}

// apps also exists under WebStorage and other unrelated branches. Only the
// canonical Steam settings path owns game launch options. Require uniqueness
// at every level so duplicate ancestors never silently select one account tree.
func steamLaunchAppsBlock(nodes []vdfNode) (vdfNode, error) {
	path := []string{"UserLocalConfigStore", "Software", "Valve", "Steam", "apps"}
	var selected vdfNode
	for i, key := range path {
		var matches []vdfNode
		for _, n := range nodes {
			if strings.EqualFold(n.key.value, key) {
				matches = append(matches, n)
			}
		}
		location := strings.Join(path[:i+1], "/")
		if len(matches) != 1 {
			return vdfNode{}, fmt.Errorf("localconfig.vdf must contain exactly one block at %s (found %d)", location, len(matches))
		}
		selected = matches[0]
		if !selected.block {
			return vdfNode{}, fmt.Errorf("localconfig.vdf path is not a block: %s", location)
		}
		nodes = selected.children
	}
	return selected, nil
}
