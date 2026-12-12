package inbox

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ImapClient is a deliberately tiny IMAP client with zero third-party deps.
// By default it operates read-only (EXAMINE + BODY.PEEK). When archiving is enabled
// for INBOX, it uses SELECT and moves only matched confirmations/rejections to Archive
// (via UID MOVE, or UID COPY + \Deleted + EXPUNGE) without ever marking mail \Seen.
type ImapClient struct {
	conn         net.Conn
	r            *bufio.Reader
	seq          int
	capabilities string
}

type imapResponse struct {
	text     string
	literals [][]byte
}

var (
	imapGreetRE     = regexp.MustCompile(`(?i)^\* (OK|PREAUTH)`)
	imapLiteralRE   = regexp.MustCompile(`\{(\d+)\+?\}$`)
	imapSearchRE    = regexp.MustCompile(`(?i)^\* SEARCH\s*(.*)$`)
	imapFetchRE     = regexp.MustCompile(`(?i)^\* \d+ FETCH`)
	imapUIDRE       = regexp.MustCompile(`(?i)UID (\d+)`)
	imapBodyLitRE   = regexp.MustCompile(`(?i)BODY\[[^\]]*\](?:<\d+>)?\s*\x00LIT(\d+)\x00`)
	imapBodyQuoteRE = regexp.MustCompile(`(?i)BODY\[[^\]]*\](?:<\d+>)?\s*"((?:[^"\\]|\\.)*)"`)
)

func (c *ImapClient) Connect(host string, port int, useTLS bool, timeout time.Duration) error {
	if port == 0 {
		port = 993
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: timeout}
	var conn net.Conn
	var err error
	if useTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	c.conn = conn
	c.r = bufio.NewReaderSize(conn, 64*1024)

	greet, err := c.readResponse()
	if err != nil {
		_ = conn.Close()
		return err
	}
	if !imapGreetRE.MatchString(greet.text) {
		_ = conn.Close()
		return errors.New("bad IMAP greeting")
	}
	return nil
}

func (c *ImapClient) readResponse() (imapResponse, error) {
	var text strings.Builder
	var literals [][]byte
	for {
		line, err := c.r.ReadString('\n')
		if err != nil {
			return imapResponse{}, err
		}
		line = strings.TrimRight(line, "\r\n")
		if m := imapLiteralRE.FindStringSubmatchIndex(line); m != nil {
			n, err := strconv.Atoi(line[m[2]:m[3]])
			if err != nil {
				return imapResponse{}, err
			}
			lit := make([]byte, n)
			if _, err := io.ReadFull(c.r, lit); err != nil {
				return imapResponse{}, err
			}
			text.WriteString(line[:m[0]])
			fmt.Fprintf(&text, "\x00LIT%d\x00", len(literals))
			literals = append(literals, lit)
			continue
		}
		text.WriteString(line)
		return imapResponse{text: text.String(), literals: literals}, nil
	}
}

func (c *ImapClient) cmd(command string) ([]imapResponse, error) {
	c.seq++
	tag := fmt.Sprintf("J%d", c.seq)
	if _, err := fmt.Fprintf(c.conn, "%s %s\r\n", tag, command); err != nil {
		return nil, err
	}
	var untagged []imapResponse
	for {
		r, err := c.readResponse()
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(r.text, "* ") {
			untagged = append(untagged, r)
			continue
		}
		if strings.HasPrefix(r.text, "+") {
			continue
		}
		if strings.HasPrefix(r.text, tag+" ") {
			status := r.text[len(tag)+1:]
			if len(status) >= 2 && strings.EqualFold(status[:2], "OK") {
				return untagged, nil
			}
			if len(status) > 200 {
				status = status[:200]
			}
			return nil, fmt.Errorf("IMAP: %s", status)
		}
	}
}

func imapQuote(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errors.New("illegal character in IMAP string")
	}
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
	return `"` + escaped + `"`, nil
}

func hasNonASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return true
		}
	}
	return false
}

func (c *ImapClient) Login(user, pass string) error {
	capsResp, err := c.cmd("CAPABILITY")
	if err != nil {
		return err
	}
	var parts []string
	for _, r := range capsResp {
		parts = append(parts, r.text)
	}
	c.capabilities = strings.Join(parts, " ")
	upper := strings.ToUpper(c.capabilities)
	if hasNonASCII(user+pass) && strings.Contains(upper, "SASL-IR") && strings.Contains(upper, "AUTH=PLAIN") {
		tok := base64.StdEncoding.EncodeToString([]byte("\x00" + user + "\x00" + pass))
		_, err = c.cmd("AUTHENTICATE PLAIN " + tok)
		return err
	}
	qu, err := imapQuote(user)
	if err != nil {
		return err
	}
	qp, err := imapQuote(pass)
	if err != nil {
		return err
	}
	_, err = c.cmd("LOGIN " + qu + " " + qp)
	return err
}

// Examine opens a mailbox in strict read-only mode so the server never changes message flags.
func (c *ImapClient) Examine(mailbox string) error {
	qm, err := imapQuote(mailbox)
	if err != nil {
		return err
	}
	_, err = c.cmd("EXAMINE " + qm)
	return err
}

// Select opens a mailbox read-write (used only on INBOX when archiving handled outcomes).
func (c *ImapClient) Select(mailbox string) error {
	qm, err := imapQuote(mailbox)
	if err != nil {
		return err
	}
	_, err = c.cmd("SELECT " + qm)
	return err
}

func (c *ImapClient) hasCapability(capName string) bool {
	want := strings.ToUpper(capName)
	for _, tok := range strings.Fields(strings.ToUpper(c.capabilities)) {
		if tok == want {
			return true
		}
	}
	return false
}

// ArchiveUIDs marks the given UIDs as read (\Seen) and moves them from the currently selected mailbox to archiveMailbox.
func (c *ImapClient) ArchiveUIDs(uids []int, archiveMailbox string) error {
	if len(uids) == 0 {
		return nil
	}
	qDst, err := imapQuote(archiveMailbox)
	if err != nil {
		return err
	}
	useMove := c.hasCapability("MOVE")
	useUIDPlus := c.hasCapability("UIDPLUS")

	for i := 0; i < len(uids); i += 100 {
		chunk := uids[i:min(i+100, len(uids))]
		sIDs := make([]string, len(chunk))
		for k, id := range chunk {
			sIDs[k] = strconv.Itoa(id)
		}
		seqSet := strings.Join(sIDs, ",")
		if _, err := c.cmd(fmt.Sprintf(`UID STORE %s +FLAGS.SILENT (\Seen)`, seqSet)); err != nil {
			return err
		}
		if useMove {
			if _, err := c.cmd(fmt.Sprintf("UID MOVE %s %s", seqSet, qDst)); err != nil {
				return err
			}
			continue
		}
		if _, err := c.cmd(fmt.Sprintf("UID COPY %s %s", seqSet, qDst)); err != nil {
			return err
		}
		if _, err := c.cmd(fmt.Sprintf(`UID STORE %s +FLAGS.SILENT (\Deleted)`, seqSet)); err != nil {
			return err
		}
		if useUIDPlus {
			if _, err := c.cmd("UID EXPUNGE " + seqSet); err != nil {
				return err
			}
		} else {
			if _, err := c.cmd("EXPUNGE"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *ImapClient) UIDSearchSince(since time.Time) ([]int, error) {
	months := []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
	u := since.UTC()
	dateStr := fmt.Sprintf("%d-%s-%d", u.Day(), months[u.Month()-1], u.Year())
	res, err := c.cmd("UID SEARCH SINCE " + dateStr)
	if err != nil {
		return nil, err
	}
	var uids []int
	for _, r := range res {
		m := imapSearchRE.FindStringSubmatch(r.text)
		if m == nil {
			continue
		}
		for _, tok := range strings.Fields(m[1]) {
			if n, err := strconv.Atoi(tok); err == nil && n > 0 {
				uids = append(uids, n)
			}
		}
	}
	return uids, nil
}

func (c *ImapClient) FetchSection(uids []int, section string, maxBytes int) (map[int][]byte, error) {
	out := make(map[int][]byte, len(uids))
	partial := ""
	if maxBytes > 0 {
		partial = fmt.Sprintf("<0.%d>", maxBytes)
	}
	for i := 0; i < len(uids); i += 200 {
		end := min(i+200, len(uids))
		chunk := uids[i:end]
		sIDs := make([]string, len(chunk))
		for k, id := range chunk {
			sIDs[k] = strconv.Itoa(id)
		}
		res, err := c.cmd(fmt.Sprintf("UID FETCH %s (UID BODY.PEEK[%s]%s)", strings.Join(sIDs, ","), section, partial))
		if err != nil {
			return nil, err
		}
		for _, r := range res {
			if !imapFetchRE.MatchString(r.text) {
				continue
			}
			um := imapUIDRE.FindStringSubmatch(r.text)
			if um == nil {
				continue
			}
			uid, err := strconv.Atoi(um[1])
			if err != nil || uid <= 0 {
				continue
			}
			if lm := imapBodyLitRE.FindStringSubmatch(r.text); lm != nil {
				idx, _ := strconv.Atoi(lm[1])
				if idx >= 0 && idx < len(r.literals) {
					out[uid] = r.literals[idx]
					continue
				}
			}
			if qm := imapBodyQuoteRE.FindStringSubmatch(r.text); qm != nil {
				out[uid] = []byte(escapedCharRE.ReplaceAllString(qm[1], "$1"))
			}
		}
	}
	return out, nil
}

func (c *ImapClient) Logout() {
	if c.conn == nil {
		return
	}
	_, _ = c.cmd("LOGOUT")
	_ = c.conn.Close()
}
