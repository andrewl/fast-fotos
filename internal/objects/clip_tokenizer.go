package objects

import (
	"bufio"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"regexp"
	"strings"
)

var clipWords = regexp.MustCompile(`(?i)'s|'t|'re|'ve|'m|'ll|'d|[\p{L}]+|[\p{N}]|[^\s\p{L}\p{N}]+`)

type clipTokenizer struct {
	vocab map[string]int64
	ranks map[[2]string]int
	bytes [256]rune
}

func loadCLIPTokenizer(vocabPath, mergesPath string) (*clipTokenizer, error) {
	data, err := os.ReadFile(vocabPath)
	if err != nil {
		return nil, err
	}
	t := &clipTokenizer{ranks: make(map[[2]string]int)}
	if err := json.Unmarshal(data, &t.vocab); err != nil {
		return nil, err
	}
	f, err := os.Open(mergesPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		parts := strings.Fields(s.Text())
		if len(parts) == 2 && !strings.HasPrefix(parts[0], "#") {
			t.ranks[[2]string{parts[0], parts[1]}] = len(t.ranks)
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	next := rune(256)
	for i := 0; i < 256; i++ {
		if i >= 33 && i <= 126 || i >= 161 && i <= 172 || i >= 174 && i <= 255 {
			t.bytes[i] = rune(i)
		} else {
			t.bytes[i] = next
			next++
		}
	}
	if t.vocab["<|startoftext|>"] != 49406 || t.vocab["<|endoftext|>"] != 49407 || len(t.ranks) == 0 {
		return nil, fmt.Errorf("invalid CLIP tokenizer files")
	}
	return t, nil
}

func (t *clipTokenizer) encode(text string) ([]int64, error) {
	text = strings.ToLower(strings.Join(strings.Fields(html.UnescapeString(html.UnescapeString(text))), " "))
	ids := []int64{49406}
	for _, word := range clipWords.FindAllString(text, -1) {
		var pieces []string
		for _, b := range []byte(word) {
			pieces = append(pieces, string(t.bytes[b]))
		}
		pieces[len(pieces)-1] += "</w>"
		for len(pieces) > 1 {
			best, at := int(^uint(0)>>1), -1
			for i := 0; i < len(pieces)-1; i++ {
				if rank, ok := t.ranks[[2]string{pieces[i], pieces[i+1]}]; ok && rank < best {
					best, at = rank, i
				}
			}
			if at < 0 {
				break
			}
			pieces[at] += pieces[at+1]
			pieces = append(pieces[:at+1], pieces[at+2:]...)
		}
		for _, piece := range pieces {
			id, ok := t.vocab[piece]
			if !ok {
				return nil, fmt.Errorf("unknown CLIP token %q", piece)
			}
			ids = append(ids, id)
		}
	}
	if len(ids) >= 77 {
		return nil, fmt.Errorf("category %q exceeds CLIP's 77-token limit", text)
	}
	return append(ids, 49407), nil
}
