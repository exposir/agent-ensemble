// [INPUT]: 依赖标准库 fmt、strconv、strings、unicode
// [OUTPUT]: 提供 spawnShard 结构与 expandSpawnShards 同构 {{item}} 分片模板展开及去重校验器
// [POS]: cmd/ensemble 的同构分片派生预检层，把 --each 清单展开为互不重叠的独立子任务提示词与标签
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

const (
	minSpawnShards = 2
	maxSpawnShards = 128
)

type spawnShard struct {
	Item   string
	Label  string
	Prompt string
}

func expandSpawnShards(goalTemplate, baseLabel, eachRaw string) ([]spawnShard, error) {
	items := splitShardItems(eachRaw)
	if len(items) < minSpawnShards {
		return nil, fmt.Errorf("--each requires at least %d non-empty shard items (got %d); run a single spawn directly instead", minSpawnShards, len(items))
	}
	if len(items) > maxSpawnShards {
		return nil, fmt.Errorf("--each exceeds maximum shard limit (%d > %d)", len(items), maxSpawnShards)
	}
	if !strings.Contains(goalTemplate, "{{item}}") {
		return nil, fmt.Errorf("--each requires {{item}} placeholder in goal template so every shard receives a distinct target")
	}

	totalStr := strconv.Itoa(len(items))
	seenPrompts := make(map[string]string, len(items))
	usedLabels := make(map[string]bool, len(items))
	out := make([]spawnShard, 0, len(items))

	trimmedBase := strings.TrimSpace(baseLabel)
	hasLabelTemplate := strings.Contains(trimmedBase, "{{item}}") || strings.Contains(trimmedBase, "{{index}}")

	for i, item := range items {
		idx := i + 1
		idxStr := strconv.Itoa(idx)

		prompt := strings.ReplaceAll(goalTemplate, "{{item}}", item)
		prompt = strings.ReplaceAll(prompt, "{{index}}", idxStr)
		prompt = strings.ReplaceAll(prompt, "{{total}}", totalStr)
		prompt = strings.TrimSpace(prompt)
		if prompt == "" {
			return nil, fmt.Errorf("expanded shard #%d prompt is empty", idx)
		}
		if prevItem, dup := seenPrompts[prompt]; dup {
			return nil, fmt.Errorf("duplicate expanded shard prompt for %q and %q; each shard must be distinct", prevItem, item)
		}
		seenPrompts[prompt] = item

		slug := slugifyShardItem(item, idx)
		var label string
		switch {
		case hasLabelTemplate:
			label = strings.ReplaceAll(trimmedBase, "{{item}}", slug)
			label = strings.ReplaceAll(label, "{{index}}", idxStr)
			label = strings.ReplaceAll(label, "{{total}}", totalStr)
		case trimmedBase != "":
			label = trimmedBase + "-" + slug
		default:
			label = slug
		}
		if usedLabels[label] {
			label = fmt.Sprintf("%s-%d", label, idx)
		}
		usedLabels[label] = true

		out = append(out, spawnShard{
			Item:   item,
			Label:  label,
			Prompt: prompt,
		})
	}
	return out, nil
}

func splitShardItems(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if s := strings.TrimSpace(f); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func slugifyShardItem(item string, idx int) string {
	var b strings.Builder
	prevDash := false
	count := 0
	for _, r := range strings.TrimSpace(item) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.' {
			b.WriteRune(r)
			prevDash = false
			count++
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
			count++
		}
		if count >= 28 {
			break
		}
	}
	res := strings.Trim(b.String(), "-.")
	if res == "" {
		return fmt.Sprintf("shard-%d", idx)
	}
	return res
}
