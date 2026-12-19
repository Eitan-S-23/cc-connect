package config

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"

	"github.com/BurntSushi/toml"
)

func (p ProjectConfig) EffectiveLanguage(global string) string {
	if p.Language != "" {
		return p.Language
	}
	return global
}

func (p ProjectConfig) EffectiveTTSMode(global TTSConfig) string {
	mode := p.TTSMode
	if mode == "" {
		mode = ResolveTTSConfigForProject(global, p.Name).TTSMode
	}
	if mode == "always" {
		return mode
	}
	return "voice_only"
}

func SaveProjectLanguage(project, language string) error {
	if language == "" {
		language = "auto"
	}
	return patchProjectPreferences(project, false, []preferenceEdit{{"language", language}})
}

func SaveProjectTTSMode(project, mode string) error {
	if mode != "always" && mode != "voice_only" {
		return errors.New("invalid speech mode")
	}
	return patchProjectPreferences(project, false, []preferenceEdit{{"tts_mode", mode}})
}

func SaveProjectDisplay(project string, mode *string, thinking *bool, thinkingMax, toolMax *int, tool *bool) error {
	var edits []preferenceEdit
	if mode != nil {
		edits = append(edits, preferenceEdit{"mode", *mode})
	}
	if thinking != nil {
		edits = append(edits, preferenceEdit{"thinking_messages", *thinking})
	}
	if tool != nil {
		edits = append(edits, preferenceEdit{"tool_messages", *tool})
	}
	if thinkingMax != nil {
		edits = append(edits, preferenceEdit{"thinking_max_len", int64(*thinkingMax)})
	}
	if toolMax != nil {
		edits = append(edits, preferenceEdit{"tool_max_len", int64(*toolMax)})
	}
	return patchProjectPreferences(project, true, edits)
}

type preferenceEdit struct {
	key   string
	value any
}

// Patch all fields of a command in one write. Verify the complete untyped TOML
// tree first, so ambiguous headers or multiline strings cannot redirect an edit.
func patchProjectPreferences(project string, display bool, edits []preferenceEdit) error {
	configMu.Lock()
	defer configMu.Unlock()
	raw, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read project preferences: %w", err)
	}
	var want, got map[string]any
	if err := toml.Unmarshal(raw, &want); err != nil {
		return errors.New("invalid config for project preferences")
	}
	projects, _ := want["projects"].([]map[string]any)
	lines, trailing := splitConfigLines(string(raw))
	spans := buildRawProjectSpans(lines)
	if len(projects) != len(spans) {
		return errors.New("ambiguous project layout")
	}
	for i, p := range projects {
		if p["name"] != project {
			continue
		}
		start, end := spans[i].start, spans[i].end
		if display {
			settings, ok := p["display"].(map[string]any)
			if !ok {
				settings = make(map[string]any)
				p["display"] = settings
				lines = insertLines(lines, end+1, []string{"[projects.display]"})
				end++
			}
			p = settings
			for start <= end && !matchTableHeader(lines[start], "[projects.display]") {
				start++
			}
			if start > end {
				return errors.New("unsupported project display layout")
			}
		}
		last := start
		for last < end && !isAnyTableHeader(lines[last+1]) {
			last++
		}
		for _, edit := range edits {
			value := fmt.Sprint(edit.value)
			if str, ok := edit.value.(string); ok {
				value = strconv.Quote(str)
			}
			p[edit.key] = edit.value
			n := len(lines)
			lines = upsertTomlRawKey(lines, start+1, last, edit.key, value)
			last += len(lines) - n
		}
		content := joinConfigLines(lines, trailing)
		if toml.Unmarshal([]byte(content), &got) != nil || !reflect.DeepEqual(want, got) {
			return errors.New("could not safely update project settings")
		}
		if content == string(raw) {
			return nil
		}
		return writeConfigText(content)
	}
	return errors.New("project not found in config")
}
