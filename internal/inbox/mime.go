package inbox

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/quotedprintable"
	"regexp"
	"strings"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/ianaindex"

	"github.com/moroz/reverse-ats/internal/normalize"
)

type Address struct {
	Name    string
	Address string
	Domain  string
}

var (
	headerUnfoldRE  = regexp.MustCompile(`\r?\n[ \t]+`)
	headerLineRE    = regexp.MustCompile(`^([!-9;-~]+):\s*(.*)$`)
	angleAddrRE     = regexp.MustCompile(`^(.*?)<\s*([^>]+?)\s*>`)
	bareEmailRE     = regexp.MustCompile(`[^\s<>"]+@[^\s<>"]+`)
	escapedCharRE   = regexp.MustCompile(`\\(.)`)
	adjEncWordRE    = regexp.MustCompile(`(?i)(=\?[^?]+\?[BQ]\?[^?]*\?=)\s+(=\?)`)
	encWordRE       = regexp.MustCompile(`(?i)=\?([^?*]+)(?:\*[^?]*)?\?([BQ])\?([^?]*)\?=`)
	whitespaceAllRE = regexp.MustCompile(`\s+`)
)

func decodeCharset(data []byte, charset string) string {
	cs := strings.ToLower(strings.TrimSpace(charset))
	if cs == "" || cs == "utf-8" || cs == "utf8" || cs == "us-ascii" || cs == "ascii" {
		return string(data)
	}
	if cs == "latin1" || cs == "iso-8859-1" || cs == "iso8859-1" {
		if dec, err := charmap.ISO8859_1.NewDecoder().Bytes(data); err == nil {
			return string(dec)
		}
	}
	if enc, err := ianaindex.MIME.Encoding(cs); err == nil && enc != nil {
		if dec, err := enc.NewDecoder().Bytes(data); err == nil {
			return string(dec)
		}
	}
	return string(data)
}

func decodeQPBytes(s string) []byte {
	r := quotedprintable.NewReader(strings.NewReader(s))
	b, err := io.ReadAll(r)
	if err != nil {
		return []byte(s)
	}
	return b
}

// DecodeWords decodes RFC 2047 encoded-words (=?utf-8?B?...?= / =?iso-8859-1?Q?...?=).
func DecodeWords(s string) string {
	// Collapse whitespace between adjacent encoded words per RFC 2047 §6.2.
	for {
		next := adjEncWordRE.ReplaceAllString(s, "$1$2")
		if next == s {
			break
		}
		s = next
	}
	dec := &mime.WordDecoder{
		CharsetReader: func(charset string, input io.Reader) (io.Reader, error) {
			b, err := io.ReadAll(input)
			if err != nil {
				return nil, err
			}
			return strings.NewReader(decodeCharset(b, charset)), nil
		},
	}
	if out, err := dec.DecodeHeader(s); err == nil {
		return out
	}
	return encWordRE.ReplaceAllStringFunc(s, func(m string) string {
		sub := encWordRE.FindStringSubmatch(m)
		if len(sub) != 4 {
			return m
		}
		cs, enc, data := sub[1], strings.ToUpper(sub[2]), sub[3]
		var raw []byte
		if enc == "B" {
			var err error
			raw, err = base64.StdEncoding.DecodeString(data)
			if err != nil {
				raw, _ = base64.RawStdEncoding.DecodeString(data)
			}
		} else {
			raw = decodeQPBytes(strings.ReplaceAll(data, "_", " "))
		}
		return decodeCharset(raw, cs)
	})
}

func ParseHeaders(raw string) map[string]string {
	out := make(map[string]string)
	unfolded := headerUnfoldRE.ReplaceAllString(raw, " ")
	for _, line := range strings.Split(strings.ReplaceAll(unfolded, "\r\n", "\n"), "\n") {
		m := headerLineRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		k := strings.ToLower(m[1])
		if prev, ok := out[k]; ok && prev != "" {
			out[k] = prev + ", " + m[2]
		} else {
			out[k] = m[2]
		}
	}
	return out
}

func ParseAddress(from string) Address {
	decoded := strings.TrimSpace(DecodeWords(from))
	var addr, name string
	if m := angleAddrRE.FindStringSubmatch(decoded); m != nil {
		name = m[1]
		addr = strings.ToLower(strings.TrimSpace(m[2]))
	} else {
		addr = strings.ToLower(bareEmailRE.FindString(decoded))
		name = strings.Replace(decoded, addr, "", 1)
	}
	name = strings.Trim(name, "\"' \t")
	name = escapedCharRE.ReplaceAllString(name, "$1")
	domain := ""
	if at := strings.LastIndexByte(addr, '@'); at >= 0 && at+1 < len(addr) {
		domain = addr[at+1:]
	}
	return Address{Name: name, Address: addr, Domain: domain}
}

// ParseAddresses parses comma-separated RFC 5322 addresses (respecting quoted strings & angle brackets).
func ParseAddresses(raw string) []Address {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var parts []string
	var cur strings.Builder
	inQuote := false
	inAngle := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inQuote {
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(raw) {
				i++
				cur.WriteByte(raw[i])
			} else if c == '"' {
				inQuote = false
			}
			continue
		}
		switch c {
		case '"':
			inQuote = true
			cur.WriteByte(c)
		case '<':
			inAngle = true
			cur.WriteByte(c)
		case '>':
			inAngle = false
			cur.WriteByte(c)
		case ',':
			if !inAngle {
				parts = append(parts, cur.String())
				cur.Reset()
			} else {
				cur.WriteByte(c)
			}
		default:
			cur.WriteByte(c)
		}
	}
	if strings.TrimSpace(cur.String()) != "" {
		parts = append(parts, cur.String())
	}
	out := make([]Address, 0, len(parts))
	for _, p := range parts {
		a := ParseAddress(p)
		if a.Address != "" {
			out = append(out, a)
		}
	}
	return out
}

func splitHeaderBody(raw []byte) (map[string]string, []byte) {
	if idx := bytes.Index(raw, []byte("\r\n\r\n")); idx >= 0 {
		return ParseHeaders(string(raw[:idx])), raw[idx+4:]
	}
	if idx := bytes.Index(raw, []byte("\n\n")); idx >= 0 {
		return ParseHeaders(string(raw[:idx])), raw[idx+2:]
	}
	return ParseHeaders(string(raw)), nil
}

func headerParam(hdr, name string) string {
	if hdr == "" {
		return ""
	}
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(name) + `\*?=\s*(?:"([^"]*)"|([^;\s]+))`)
	m := re.FindStringSubmatch(hdr)
	if m == nil {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

// EmailBody holds both extracted plain text (used for classification & clean reading)
// and optional HTML body (for sandboxed rich viewing in the CRM UI).
type EmailBody struct {
	Calendars []string `json:"-"`
	Text      string
	HTML      string
}

// ExtractText extracts readable text from a raw RFC 5322 / MIME email (prefers text/plain, falls back to stripped HTML).
func ExtractText(raw []byte) string {
	return ExtractBody(raw).Text
}

// ExtractBody extracts both plain text and HTML from a raw RFC 5322 / MIME email.
func ExtractBody(raw []byte) EmailBody {
	var calendars []string
	text, html := extractBodyDepth(raw, 0, &calendars)
	text = strings.TrimSpace(text)
	html = strings.TrimSpace(html)
	if text == "" && html != "" {
		text = strings.TrimSpace(normalize.HTMLToText(html))
	}
	return EmailBody{Text: text, HTML: html, Calendars: calendars}
}

func extractBodyDepth(raw []byte, depth int, calendars *[]string) (plainOut string, htmlOut string) {
	headers, body := splitHeaderBody(raw)
	ctype := strings.ToLower(headers["content-type"])
	if ctype == "" {
		ctype = "text/plain"
	}
	if depth < 5 && strings.HasPrefix(ctype, "multipart/") {
		boundary := headerParam(headers["content-type"], "boundary")
		if boundary == "" {
			return "", ""
		}
		sep := []byte("--" + boundary)
		rawParts := bytes.Split(body, sep)
		if len(rawParts) <= 1 {
			return "", ""
		}
		var plainParts []string
		var htmlParts []string
		for _, p := range rawParts[1:] {
			if bytes.HasPrefix(p, []byte("--")) {
				continue
			}
			p = bytes.TrimPrefix(p, []byte("\r\n"))
			p = bytes.TrimPrefix(p, []byte("\n"))
			pt, ph := extractBodyDepth(p, depth+1, calendars)
			if strings.TrimSpace(pt) != "" {
				plainParts = append(plainParts, pt)
			}
			if strings.TrimSpace(ph) != "" {
				htmlParts = append(htmlParts, ph)
			}
		}
		return strings.Join(plainParts, "\n"), strings.Join(htmlParts, "\n")
	}
	isCalendar := calendarPart(ctype, headerParam(headers["content-disposition"], "filename")) || calendarPart(ctype, headerParam(headers["content-type"], "name"))
	if !isCalendar && !strings.HasPrefix(ctype, "text/") {
		return "", ""
	}
	cte := strings.ToLower(strings.TrimSpace(headers["content-transfer-encoding"]))
	var data []byte
	switch cte {
	case "base64":
		cleaned := whitespaceAllRE.ReplaceAllString(string(body), "")
		b, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			b, _ = base64.RawStdEncoding.DecodeString(cleaned)
		}
		data = b
	case "quoted-printable":
		data = decodeQPBytes(string(body))
	default:
		data = body
	}
	charset := headerParam(headers["content-type"], "charset")
	if charset == "" {
		charset = "utf-8"
	}
	text := decodeCharset(data, charset)
	if isCalendar {
		*calendars = append(*calendars, text)
		return "", ""
	}
	if strings.HasPrefix(ctype, "text/html") {
		return "", text
	}
	return text, ""
}
