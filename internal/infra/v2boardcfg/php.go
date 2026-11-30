package conf

import (
	"fmt"
	"strconv"
	"strings"
)

// ParsePHP reads "<?php return array (...);" as var_export writes it. Only
// literals are accepted: a call, constant, variable or concatenation is an
// error that names its line, never evaluated and never skipped.
func ParsePHP(src string) (map[string]any, error) {
	p := &phpParser{s: src}
	p.space()
	if !p.eat("<?php") {
		return nil, p.fail("文件不是以 <?php 开头")
	}
	p.space()
	if !p.word("return") {
		return nil, p.fail("只支持 return array(...)")
	}
	v, err := p.value(0)
	if err != nil {
		return nil, err
	}
	p.space()
	p.eat(";")
	p.space()
	p.eat("?>")
	p.space()
	if p.i != len(p.s) {
		return nil, p.fail("数组之后还有内容")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, p.fail("return 的不是数组")
	}
	return m, nil
}

type phpParser struct {
	s string
	i int
}

func (p *phpParser) fail(msg string) error {
	return fmt.Errorf("第 %d 行: %s", 1+strings.Count(p.s[:min(p.i, len(p.s))], "\n"), msg)
}

func (p *phpParser) space() {
	for p.i < len(p.s) {
		switch {
		case strings.ContainsRune(" \t\r\n", rune(p.s[p.i])):
			p.i++
		case strings.HasPrefix(p.s[p.i:], "//"), p.s[p.i] == '#' && !strings.HasPrefix(p.s[p.i:], "#["):
			if n := strings.IndexByte(p.s[p.i:], '\n'); n >= 0 {
				p.i += n
			} else {
				p.i = len(p.s)
			}
		case strings.HasPrefix(p.s[p.i:], "/*"):
			n := strings.Index(p.s[p.i+2:], "*/")
			if n < 0 {
				return
			}
			p.i += n + 4
		default:
			return
		}
	}
}

func (p *phpParser) eat(t string) bool {
	if strings.HasPrefix(p.s[p.i:], t) {
		p.i += len(t)
		return true
	}
	return false
}

func isWord(c byte) bool {
	return c == '_' || c == '\\' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// word consumes the keyword w, case-insensitively, as a whole word.
func (p *phpParser) word(w string) bool {
	if len(p.s)-p.i < len(w) || !strings.EqualFold(p.s[p.i:p.i+len(w)], w) {
		return false
	}
	if e := p.i + len(w); e < len(p.s) && isWord(p.s[e]) {
		return false
	}
	p.i += len(w)
	return true
}

func (p *phpParser) value(depth int) (any, error) {
	if depth > 32 {
		return nil, p.fail("嵌套过深")
	}
	p.space()
	if p.i >= len(p.s) {
		return nil, p.fail("意外结束")
	}
	switch c := p.s[p.i]; {
	case c == '\'' || c == '"':
		return p.str()
	case c == '[':
		p.i++
		return p.array(']', depth)
	case c == '-' || c >= '0' && c <= '9':
		return p.number()
	case p.word("array"):
		p.space()
		if !p.eat("(") {
			return nil, p.fail("array 之后缺少 (")
		}
		return p.array(')', depth)
	case p.word("true"):
		return true, nil
	case p.word("false"):
		return false, nil
	case p.word("null"):
		return nil, nil
	}
	return nil, p.fail("不支持的内容（只接受字符串、数字、布尔、null 和数组）")
}

func (p *phpParser) array(end byte, depth int) (any, error) {
	m, next := map[string]any{}, int64(0)
	for {
		p.space()
		if p.i < len(p.s) && p.s[p.i] == end {
			p.i++
			return m, nil
		}
		v, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		p.space()
		key := strconv.FormatInt(next, 10)
		if p.eat("=>") {
			switch k := v.(type) {
			case string:
				key = k
			case int64:
				key = strconv.FormatInt(k, 10)
				next = max(next, k)
			default:
				return nil, p.fail("数组的键必须是字符串或整数")
			}
			if v, err = p.value(depth + 1); err != nil {
				return nil, err
			}
		}
		if n, err := strconv.ParseInt(key, 10, 64); err == nil && n >= next {
			next = n + 1
		}
		m[key] = v
		p.space()
		if p.eat(",") {
			continue
		}
		if p.i >= len(p.s) || p.s[p.i] != end {
			return nil, p.fail("缺少逗号或括号（不支持拼接和表达式）")
		}
	}
}

func (p *phpParser) str() (any, error) {
	q := p.s[p.i]
	start := p.i
	p.i++
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		p.i++
		switch {
		case c == q:
			return b.String(), nil
		case c == '$' && q == '"':
			return nil, p.fail("不支持字符串内插变量")
		case c == '\\' && p.i < len(p.s):
			n := p.s[p.i]
			switch {
			case n == '\\' || n == q:
				b.WriteByte(n)
			case q == '\'':
				b.WriteByte('\\')
				b.WriteByte(n)
			case n == 'n':
				b.WriteByte('\n')
			case n == 't':
				b.WriteByte('\t')
			case n == 'r':
				b.WriteByte('\r')
			case n == '$':
				b.WriteByte('$')
			default:
				return nil, p.fail("不支持的转义")
			}
			p.i++
		default:
			b.WriteByte(c)
		}
	}
	p.i = start
	return nil, p.fail("字符串没有结束")
}

func (p *phpParser) number() (any, error) {
	start := p.i
	for p.i < len(p.s) && (strings.IndexByte("+-.eE", p.s[p.i]) >= 0 || p.s[p.i] >= '0' && p.s[p.i] <= '9') {
		p.i++
	}
	t := p.s[start:p.i]
	if n, err := strconv.ParseInt(t, 10, 64); err == nil {
		return n, nil
	}
	if f, err := strconv.ParseFloat(t, 64); err == nil {
		return f, nil
	}
	p.i = start
	return nil, p.fail("无法识别的数字")
}
