package webpage

// The addresses of web pages as JavaScript's URL class reads and writes them (the WHATWG URL standard): remote.js
// checks `new URL(raw)` and webpage.js makes every address of a page absolute with `new URL(u, base).href`. Go's
// net/url parses and escapes differently (no IPv4 in hex or as one number, other characters percent-encoded, no
// default port dropped, "http://a" without the "/"), so the saved pages and the addresses checked would differ from
// Node's. This is the standard's parser for what pages contain: special schemes (http, https, ws, wss, ftp, file),
// relative addresses, opaque ones (data:, mailto:, javascript:), hosts as domains (IDNA), IPv4 in all its forms and
// IPv6. Encodings other than UTF-8 for the query are not supported (Node's URL class does not either).

import (
	"net/netip"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// URL is a parsed address. Href is its serialisation.
type URL struct {
	Scheme   string // without ":", lower case
	Username string
	Password string
	HasHost  bool
	Host     string // serialised: a domain, 1.2.3.4 or [v6]
	Port     string // "" when none or the scheme's default
	Opaque   bool   // an opaque path (data:, mailto:…): cannot be the base of a relative address
	Path     []string
	OpPath   string // the opaque path
	Query    *string
	Fragment *string
}

var specialPorts = map[string]string{"ftp": "21", "file": "", "http": "80", "https": "443", "ws": "80", "wss": "443"}

func isSpecial(scheme string) bool { _, ok := specialPorts[scheme]; return ok }

// Hostname is url.hostname: the host (IPv6 in brackets, as in JavaScript).
func (u *URL) Hostname() string { return u.Host }

// Protocol is url.protocol ("https:").
func (u *URL) Protocol() string { return u.Scheme + ":" }

// Href is url.href.
func (u *URL) Href() string {
	var b strings.Builder
	b.WriteString(u.Scheme)
	b.WriteByte(':')
	if u.HasHost {
		b.WriteString("//")
		if u.Username != "" || u.Password != "" {
			b.WriteString(u.Username)
			if u.Password != "" {
				b.WriteByte(':')
				b.WriteString(u.Password)
			}
			b.WriteByte('@')
		}
		b.WriteString(u.Host)
		if u.Port != "" {
			b.WriteByte(':')
			b.WriteString(u.Port)
		}
	}
	if u.Opaque {
		b.WriteString(u.OpPath)
	} else {
		if !u.HasHost && len(u.Path) > 1 && u.Path[0] == "" {
			b.WriteString("/.")
		}
		for _, seg := range u.Path {
			b.WriteByte('/')
			b.WriteString(seg)
		}
	}
	if u.Query != nil {
		b.WriteByte('?')
		b.WriteString(*u.Query)
	}
	if u.Fragment != nil {
		b.WriteByte('#')
		b.WriteString(*u.Fragment)
	}
	return b.String()
}

// Host with the port, as url.host.
func (u *URL) HostPort() string {
	if u.Port != "" {
		return u.Host + ":" + u.Port
	}
	return u.Host
}

// ---------- percent-encode sets ----------

func inC0(c rune) bool       { return c < 0x20 || c > 0x7e }
func inFragment(c rune) bool { return inC0(c) || strings.ContainsRune(" \"<>`", c) }
func inQuery(c rune) bool    { return inC0(c) || strings.ContainsRune(" \"#<>", c) }
func inSpecialQuery(c rune) bool {
	return inQuery(c) || c == '\''
}

// The path set of Node 22 (before the standard added "^").
func inPath(c rune) bool { return inQuery(c) || strings.ContainsRune("?`{}", c) }
func inUserinfo(c rune) bool {
	return inPath(c) || strings.ContainsRune("/:;=@[\\]^|", c)
}

const upperHex = "0123456789ABCDEF"

func encodeRune(b *strings.Builder, c rune, set func(rune) bool) {
	if !set(c) {
		b.WriteRune(c)
		return
	}
	var buf [4]byte
	n := utf8.EncodeRune(buf[:], c)
	for _, x := range buf[:n] {
		b.WriteByte('%')
		b.WriteByte(upperHex[x>>4])
		b.WriteByte(upperHex[x&15])
	}
}

func encodeString(s string, set func(rune) bool) string {
	var b strings.Builder
	for _, c := range s {
		encodeRune(&b, c, set)
	}
	return b.String()
}

func percentDecode(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHexDigit(s[i+1]) && isHexDigit(s[i+2]) {
			v, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
			out = append(out, byte(v))
			i += 2
			continue
		}
		out = append(out, s[i])
	}
	return out
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func isAlpha(c rune) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isDigit(c rune) bool { return c >= '0' && c <= '9' }

// ---------- the parser ----------

const eof = rune(-1)

// ParseURL is new URL(input, base): nil when it throws. base may be nil.
func ParseURL(input string, base *URL) *URL {
	// Leading and trailing C0 controls and spaces go, tabs and newlines anywhere.
	input = strings.TrimFunc(input, func(r rune) bool { return r <= 0x20 })
	input = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, input)
	in := []rune(strings.ToValidUTF8(input, "\uFFFD"))
	u := &URL{}
	type st int
	const (
		schemeStart st = iota
		scheme
		noScheme
		specialRelativeOrAuthority
		pathOrAuthority
		relative
		relativeSlash
		specialAuthoritySlashes
		specialAuthorityIgnoreSlashes
		authority
		host
		port
		file
		fileSlash
		fileHost
		pathStart
		path
		opaquePath
		query
		fragment
	)
	state := schemeStart
	var buf strings.Builder
	atSeen, insideBrackets, passwordSeen := false, false, false
	special := false
	at := func(i int) rune {
		if i < len(in) {
			return in[i]
		}
		return eof
	}
	shorten := func() {
		if u.Scheme == "file" && len(u.Path) == 1 && isDriveLetter(u.Path[0], true) {
			return
		}
		if len(u.Path) > 0 {
			u.Path = u.Path[:len(u.Path)-1]
		}
	}
	copyBase := func(withPath bool) {
		u.Username, u.Password, u.HasHost, u.Host, u.Port = base.Username, base.Password, base.HasHost, base.Host, base.Port
		if withPath {
			u.Path = append([]string(nil), base.Path...)
			u.Query = base.Query
		}
	}
	empty := func() *string { s := ""; return &s }
	var q, f strings.Builder
	inQ, inF := false, false

	// The pointer may step back (p--) or restart (p = -1); the end of the input (eof) is seen as a character too.
	for p := 0; p <= len(in); p++ {
		c := at(p)
		switch state {
		case schemeStart:
			if isAlpha(c) {
				buf.WriteRune(c | 0x20)
				state = scheme
			} else {
				state = noScheme
				p--
			}
		case scheme:
			if isAlpha(c) || isDigit(c) || c == '+' || c == '-' || c == '.' {
				if isAlpha(c) {
					c |= 0x20
				}
				buf.WriteRune(c)
			} else if c == ':' {
				u.Scheme = buf.String()
				special = isSpecial(u.Scheme)
				buf.Reset()
				switch {
				case u.Scheme == "file":
					state = file
				case special && base != nil && base.Scheme == u.Scheme:
					state = specialRelativeOrAuthority
				case special:
					state = specialAuthoritySlashes
				case at(p+1) == '/':
					state = pathOrAuthority
					p++
				default:
					u.Opaque = true
					state = opaquePath
				}
			} else {
				buf.Reset()
				u.Scheme = ""
				state = noScheme
				p = -1
			}
		case noScheme:
			if base == nil || (base.Opaque && c != '#') {
				return nil
			}
			if base.Opaque && c == '#' {
				u.Scheme, u.Opaque, u.OpPath, u.Query = base.Scheme, true, base.OpPath, base.Query
				special = isSpecial(u.Scheme)
				inF = true
				state = fragment
			} else if base.Scheme != "file" {
				state = relative
				p--
			} else {
				state = file
				p--
			}
		case specialRelativeOrAuthority:
			if c == '/' && at(p+1) == '/' {
				state = specialAuthorityIgnoreSlashes
				p++
			} else {
				state = relative
				p--
			}
		case pathOrAuthority:
			if c == '/' {
				state = authority
			} else {
				state = path
				p--
			}
		case relative:
			u.Scheme = base.Scheme
			special = isSpecial(u.Scheme)
			if c == '/' || (special && c == '\\') {
				state = relativeSlash
			} else {
				copyBase(true)
				switch c {
				case '?':
					u.Query = nil
					inQ = true
					state = query
				case '#':
					inF = true
					state = fragment
				case eof:
				default:
					u.Query = nil
					shorten()
					state = path
					p--
				}
			}
		case relativeSlash:
			if special && (c == '/' || c == '\\') {
				state = specialAuthorityIgnoreSlashes
			} else if c == '/' {
				state = authority
			} else {
				copyBase(false)
				state = path
				p--
			}
		case specialAuthoritySlashes:
			if c == '/' && at(p+1) == '/' {
				p++
			} else {
				p--
			}
			state = specialAuthorityIgnoreSlashes
		case specialAuthorityIgnoreSlashes:
			if c != '/' && c != '\\' {
				state = authority
				p--
			}
		case authority:
			if c == '@' {
				b := buf.String()
				if atSeen {
					b = "%40" + b
				}
				atSeen = true
				for _, cp := range b {
					if cp == ':' && !passwordSeen {
						passwordSeen = true
						continue
					}
					if passwordSeen {
						u.Password += encodeString(string(cp), inUserinfo)
					} else {
						u.Username += encodeString(string(cp), inUserinfo)
					}
				}
				buf.Reset()
			} else if c == eof || c == '/' || c == '?' || c == '#' || (special && c == '\\') {
				if atSeen && buf.Len() == 0 {
					return nil
				}
				p -= utf8.RuneCountInString(buf.String()) + 1
				buf.Reset()
				state = host
			} else {
				buf.WriteRune(c)
			}
		case host:
			if c == ':' && !insideBrackets {
				if buf.Len() == 0 {
					return nil
				}
				h, ok := parseHost(buf.String(), !special)
				if !ok {
					return nil
				}
				u.HasHost, u.Host = true, h
				buf.Reset()
				state = port
			} else if c == eof || c == '/' || c == '?' || c == '#' || (special && c == '\\') {
				p--
				if special && buf.Len() == 0 {
					return nil
				}
				h, ok := parseHost(buf.String(), !special)
				if !ok {
					return nil
				}
				u.HasHost, u.Host = true, h
				buf.Reset()
				state = pathStart
			} else {
				if c == '[' {
					insideBrackets = true
				}
				if c == ']' {
					insideBrackets = false
				}
				buf.WriteRune(c)
			}
		case port:
			if isDigit(c) {
				buf.WriteRune(c)
			} else if c == eof || c == '/' || c == '?' || c == '#' || (special && c == '\\') {
				if buf.Len() > 0 {
					digits := strings.TrimLeft(buf.String(), "0")
					if len(digits) > 5 {
						return nil
					}
					n, _ := strconv.Atoi("0" + digits)
					if n > 65535 {
						return nil
					}
					ps := strconv.Itoa(n)
					if specialPorts[u.Scheme] == ps {
						ps = ""
					}
					u.Port = ps
					buf.Reset()
				}
				state = pathStart
				p--
			} else {
				return nil
			}
		case file:
			u.Scheme = "file"
			special = true
			u.HasHost, u.Host = true, ""
			if c == '/' || c == '\\' {
				state = fileSlash
			} else if base != nil && base.Scheme == "file" {
				u.Host, u.Path, u.Query = base.Host, append([]string(nil), base.Path...), base.Query
				switch c {
				case '?':
					u.Query = nil
					inQ = true
					state = query
				case '#':
					inF = true
					state = fragment
				case eof:
				default:
					u.Query = nil
					if !startsWithDriveLetter(in[p:]) {
						shorten()
					} else {
						u.Path = nil
					}
					state = path
					p--
				}
			} else {
				state = path
				p--
			}
		case fileSlash:
			if c == '/' || c == '\\' {
				state = fileHost
			} else {
				if base != nil && base.Scheme == "file" {
					u.Host = base.Host
					if !startsWithDriveLetter(in[p:]) && len(base.Path) > 0 && isDriveLetter(base.Path[0], true) {
						u.Path = append(u.Path, base.Path[0])
					}
				}
				state = path
				p--
			}
		case fileHost:
			if c == eof || c == '/' || c == '\\' || c == '?' || c == '#' {
				p--
				if isDriveLetter(buf.String(), false) {
					state = path
				} else if buf.Len() == 0 {
					u.Host = ""
					state = pathStart
				} else {
					h, ok := parseHost(buf.String(), false)
					if !ok {
						return nil
					}
					if h == "localhost" {
						h = ""
					}
					u.Host = h
					buf.Reset()
					state = pathStart
				}
			} else {
				buf.WriteRune(c)
			}
		case pathStart:
			if special {
				state = path
				if c != '/' && c != '\\' {
					p--
				}
			} else if c == '?' {
				inQ = true
				state = query
			} else if c == '#' {
				inF = true
				state = fragment
			} else if c != eof {
				state = path
				if c != '/' {
					p--
				}
			}
		case path:
			if c == eof || c == '/' || (special && c == '\\') || c == '?' || c == '#' {
				b := buf.String()
				slash := c == '/' || (special && c == '\\')
				if isDoubleDot(b) {
					shorten()
					if !slash {
						u.Path = append(u.Path, "")
					}
				} else if isSingleDot(b) && !slash {
					u.Path = append(u.Path, "")
				} else if !isSingleDot(b) {
					if u.Scheme == "file" && len(u.Path) == 0 && isDriveLetter(b, false) {
						b = b[:1] + ":"
					}
					u.Path = append(u.Path, b)
				}
				buf.Reset()
				if c == '?' {
					inQ = true
					state = query
				}
				if c == '#' {
					inF = true
					state = fragment
				}
			} else {
				encodeRune(&buf, c, inPath)
			}
		case opaquePath:
			switch c {
			case '?':
				inQ = true
				state = query
			case '#':
				inF = true
				state = fragment
			case eof:
			default:
				var b strings.Builder
				encodeRune(&b, c, inC0)
				u.OpPath += b.String()
			}
		case query:
			if c == '#' {
				inF = true
				state = fragment
			} else if c != eof {
				if special {
					encodeRune(&q, c, inSpecialQuery)
				} else {
					encodeRune(&q, c, inQuery)
				}
			}
		case fragment:
			if c != eof {
				encodeRune(&f, c, inFragment)
			}
		}
	}
	if inQ {
		s := q.String()
		u.Query = &s
	}
	if inF {
		u.Fragment = empty()
		*u.Fragment = f.String()
	}
	return u
}

func isDoubleDot(s string) bool {
	switch strings.ToLower(s) {
	case "..", ".%2e", "%2e.", "%2e%2e":
		return true
	}
	return false
}

func isSingleDot(s string) bool { return s == "." || strings.EqualFold(s, "%2e") }

// isDriveLetter: "C:" (or "C|" when not normalized only).
func isDriveLetter(s string, normalized bool) bool {
	return len(s) == 2 && isAlpha(rune(s[0])) && (s[1] == ':' || (!normalized && s[1] == '|'))
}

func startsWithDriveLetter(r []rune) bool {
	if len(r) < 2 || !isAlpha(r[0]) || (r[1] != ':' && r[1] != '|') {
		return false
	}
	return len(r) == 2 || strings.ContainsRune("/\\?#", r[2])
}

// ---------- hosts ----------

const forbiddenHost = "\x00\t\n\r #/:<>?@[\\]^|"

func parseHost(input string, opaque bool) (string, bool) {
	if strings.HasPrefix(input, "[") {
		if !strings.HasSuffix(input, "]") {
			return "", false
		}
		a, err := netip.ParseAddr(input[1 : len(input)-1])
		if err != nil || !a.Is6() || a.Zone() != "" || strings.Contains(input, "%") {
			return "", false
		}
		return "[" + serializeIPv6(a.As16()) + "]", true
	}
	if opaque {
		for _, c := range input {
			if c != '%' && strings.ContainsRune(forbiddenHost, c) {
				return "", false
			}
		}
		return encodeString(input, inC0), true
	}
	domain := strings.ToValidUTF8(string(percentDecode(input)), "\uFFFD")
	ascii, ok := domainToASCII(domain)
	if !ok {
		return "", false
	}
	for _, c := range ascii {
		if strings.ContainsRune(forbiddenHost, c) || c <= 0x1f || c == '%' || c == 0x7f {
			return "", false
		}
	}
	if endsInNumber(ascii) {
		ip, ok := parseIPv4(ascii)
		if !ok {
			return "", false
		}
		return ip, true
	}
	return ascii, true
}

var idnaProfile = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.BidiRule(), idna.CheckJoiners(true),
	idna.VerifyDNSLength(false), idna.CheckHyphens(false), idna.StrictDomainName(false))

func domainToASCII(domain string) (string, bool) {
	ascii := true
	for i := 0; i < len(domain); i++ {
		if domain[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		xn := false
		for _, label := range strings.Split(domain, ".") {
			if len(label) >= 4 && strings.EqualFold(label[:4], "xn--") {
				xn = true
			}
		}
		if !xn {
			return strings.ToLower(domain), domain != ""
		}
	}
	out, err := idnaProfile.ToASCII(domain)
	if err != nil || out == "" {
		return "", false
	}
	return out, true
}

func endsInNumber(s string) bool {
	parts := strings.Split(s, ".")
	if parts[len(parts)-1] == "" {
		if len(parts) == 1 {
			return false
		}
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if last != "" && strings.Trim(last, "0123456789") == "" {
		return true
	}
	_, ok := parseIPv4Number(last)
	return ok
}

func parseIPv4Number(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	radix := 10
	if len(s) >= 2 && (s[:2] == "0x" || s[:2] == "0X") {
		s, radix = s[2:], 16
	} else if len(s) >= 2 && s[0] == '0' {
		s, radix = s[1:], 8
	}
	if s == "" {
		return 0, true
	}
	for _, c := range s {
		ok := false
		switch radix {
		case 10:
			ok = isDigit(c)
		case 8:
			ok = c >= '0' && c <= '7'
		case 16:
			ok = c < 0x80 && isHexDigit(byte(c))
		}
		if !ok {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, radix, 64)
	if err != nil {
		return 1 << 40, true // too large for any part: refused by the caller
	}
	return n, true
}

func parseIPv4(s string) (string, bool) {
	parts := strings.Split(s, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return "", false
	}
	nums := make([]uint64, len(parts))
	for i, p := range parts {
		n, ok := parseIPv4Number(p)
		if !ok {
			return "", false
		}
		nums[i] = n
	}
	for _, n := range nums[:len(nums)-1] {
		if n > 255 {
			return "", false
		}
	}
	last := nums[len(nums)-1]
	if last >= 1<<(8*(5-len(nums))) {
		return "", false
	}
	ip := last
	for i, n := range nums[:len(nums)-1] {
		ip += n << (8 * (3 - i))
	}
	return strconv.FormatUint(ip>>24, 10) + "." + strconv.FormatUint(ip>>16&255, 10) + "." +
		strconv.FormatUint(ip>>8&255, 10) + "." + strconv.FormatUint(ip&255, 10), true
}

// serializeIPv6 writes an IPv6 address as the standard does: lower-case hex, the first longest run of two or more
// zero pieces compressed, never the dotted IPv4 form.
func serializeIPv6(b [16]byte) string {
	var pieces [8]uint16
	for i := range pieces {
		pieces[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	start, length := -1, 1
	for i := 0; i < 8; {
		if pieces[i] != 0 {
			i++
			continue
		}
		j := i
		for j < 8 && pieces[j] == 0 {
			j++
		}
		if j-i > length {
			start, length = i, j-i
		}
		i = j
	}
	var s strings.Builder
	for i := 0; i < 8; i++ {
		if i == start {
			if i == 0 {
				s.WriteString("::")
			} else {
				s.WriteString(":")
			}
			i += length - 1
			continue
		}
		s.WriteString(strconv.FormatUint(uint64(pieces[i]), 16))
		if i < 7 {
			s.WriteByte(':')
		}
	}
	return s.String()
}

// Abs is webpage.js abs(): new URL(u, base).href, or "" when it throws (null in Node).
func Abs(u, base string) string {
	b := ParseURL(base, nil)
	if b == nil {
		return ""
	}
	r := ParseURL(u, b)
	if r == nil {
		return ""
	}
	return r.Href()
}
