package main

import (
	"bytes"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

type section struct {
	Heading string
	Text    string
}

func splitSections(body []byte) []section {
	// Markdown を構文木にすると、コードブロック内の # を見出しと誤認しない。
	doc := goldmark.DefaultParser().Parse(text.NewReader(body))
	var sections []section
	start := 0
	heading := "導入"

	appendSection := func(end int) {
		content := bytes.TrimSpace(body[start:end])
		if len(content) > 0 {
			sections = append(sections, section{
				Heading: heading,
				Text:    string(content),
			})
		}
	}

	// 最上位の見出しを境に、元の Markdown の範囲を切り出す。
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		h, ok := node.(*ast.Heading)
		if !ok || h.Lines().Len() == 0 {
			continue
		}

		lines := h.Lines()
		textStart := lines.At(0).Start
		// 見出しの文字位置から行頭に戻り、次のチャンクの開始位置にする。
		lineStart := bytes.LastIndexByte(body[:textStart], '\n') + 1

		appendSection(lineStart)
		start = lineStart
		heading = string(bytes.TrimSpace(lines.Value(body)))
	}

	// 最後の見出し以降も追加する。見出し前の本文は「導入」になる。
	appendSection(len(body))
	return sections
}
