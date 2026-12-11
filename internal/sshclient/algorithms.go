package sshclient

import (
	"fmt"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"

	"go-ssh/internal/config"
)

// Category is one of the kinds of algorithm negotiated with a server.
type Category int

const (
	KeyExchange Category = iota
	Cipher
	MAC
	HostKey
)

// Categories lists every category in the order they are shown.
var Categories = []Category{KeyExchange, Cipher, MAC, HostKey}

// Title is the heading of the category, e.g. "Key exchange".
func (c Category) Title() string {
	switch c {
	case KeyExchange:
		return "Key exchange"
	case Cipher:
		return "Ciphers"
	case MAC:
		return "MACs"
	case HostKey:
		return "Host keys"
	}
	return "?"
}

// Noun names one algorithm of the category in a sentence, e.g. "cipher".
func (c Category) Noun() string {
	switch c {
	case KeyExchange:
		return "key exchange algorithm"
	case Cipher:
		return "cipher"
	case MAC:
		return "MAC"
	case HostKey:
		return "host key algorithm"
	}
	return "algorithm"
}

// Algorithm is one entry of the catalog.
type Algorithm struct {
	Name string
	// Tag is a short note shown next to the name, e.g. "post-quantum".
	Tag string
	// Legacy algorithms have known weaknesses and are only offered on
	// request, for old servers.
	Legacy bool
}

// preferred is the order of preference of the algorithms this app knows.
// Algorithms x/crypto implements but which are missing here are appended
// in the library's order, so a newer library adds to the catalog.
var preferred = map[Category][]string{
	KeyExchange: {
		ssh.KeyExchangeMLKEM768X25519,
		ssh.KeyExchangeCurve25519,
		ssh.KeyExchangeECDHP256,
		ssh.KeyExchangeECDHP384,
		ssh.KeyExchangeECDHP521,
		ssh.KeyExchangeDH16SHA512,
		ssh.KeyExchangeDH14SHA256,
		ssh.KeyExchangeDHGEXSHA256,
		ssh.InsecureKeyExchangeDH14SHA1,
		ssh.InsecureKeyExchangeDHGEXSHA1,
		ssh.InsecureKeyExchangeDH1SHA1,
	},
	Cipher: {
		ssh.CipherChaCha20Poly1305,
		ssh.CipherAES256GCM,
		ssh.CipherAES128GCM,
		ssh.CipherAES256CTR,
		ssh.CipherAES192CTR,
		ssh.CipherAES128CTR,
		ssh.InsecureCipherAES128CBC,
		ssh.InsecureCipherTripleDESCBC,
		ssh.InsecureCipherRC4256,
		ssh.InsecureCipherRC4128,
		ssh.InsecureCipherRC4,
	},
	MAC: {
		ssh.HMACSHA512ETM,
		ssh.HMACSHA256ETM,
		ssh.HMACSHA512,
		ssh.HMACSHA256,
		ssh.HMACSHA1,
		ssh.InsecureHMACSHA196,
	},
	HostKey: {
		ssh.KeyAlgoED25519,
		ssh.KeyAlgoECDSA256,
		ssh.KeyAlgoECDSA384,
		ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoRSASHA512,
		ssh.KeyAlgoRSASHA256,
		ssh.KeyAlgoRSA,
	},
}

// aliases are other names of an algorithm a server may offer.
var aliases = map[string]string{
	"curve25519-sha256@libssh.org": ssh.KeyExchangeCurve25519,
}

// pseudo reports kex names that only signal extensions.
func pseudo(name string) bool {
	return strings.HasPrefix(name, "ext-info-") || strings.HasPrefix(name, "kex-strict-")
}

// catalog and certs are built once from the library.
var (
	catalog = map[Category][]Algorithm{}
	// certs maps a host key algorithm to its certificate algorithms.
	certs = map[string][]string{}
	// certBase maps a certificate algorithm to its host key algorithm.
	certBase = map[string]string{}
)

func lists(a ssh.Algorithms, c Category) []string {
	switch c {
	case KeyExchange:
		return a.KeyExchanges
	case Cipher:
		return a.Ciphers
	case MAC:
		return a.MACs
	case HostKey:
		return a.HostKeys
	}
	return nil
}

func isCert(name string) bool { return strings.Contains(name, "-cert") }

func init() {
	sup, ins := ssh.SupportedAlgorithms(), ssh.InsecureAlgorithms()
	for _, c := range Categories {
		secure, insecure := lists(sup, c), lists(ins, c)
		all := slices.Concat(secure, insecure)
		var names []string
		for _, n := range slices.Concat(preferred[c], all) {
			if slices.Contains(all, n) && !slices.Contains(names, n) && !(c == HostKey && isCert(n)) {
				names = append(names, n)
			}
		}
		for _, n := range names {
			catalog[c] = append(catalog[c], Algorithm{Name: n, Tag: tag(n), Legacy: slices.Contains(insecure, n)})
		}
		if c != HostKey {
			continue
		}
		for _, cert := range all {
			if !isCert(cert) {
				continue
			}
			// The longest match wins: "ssh-mldsa44-ed25519-cert" belongs to
			// "ssh-mldsa44-ed25519", not to some shorter name.
			base := ""
			for _, n := range names {
				if strings.HasPrefix(cert, n+"-cert") && len(n) > len(base) {
					base = n
				}
			}
			if base != "" {
				certs[base] = append(certs[base], cert)
				certBase[cert] = base
			}
		}
	}
}

func tag(name string) string {
	switch {
	case strings.HasPrefix(name, "mlkem"), strings.HasPrefix(name, "ssh-mldsa"):
		return "post-quantum"
	case strings.Contains(name, "-gcm@"), strings.HasPrefix(name, "chacha20-poly1305"):
		return "AEAD"
	case strings.HasSuffix(name, "-etm@openssh.com"):
		return "encrypt-then-MAC"
	}
	return ""
}

// Catalog returns the algorithms of c that can be allowed, most preferred
// first, the legacy ones last.
func Catalog(c Category) []Algorithm { return slices.Clone(catalog[c]) }

// find returns the catalog entry for name in c.
func find(c Category, name string) (Algorithm, bool) {
	if a, ok := aliases[name]; ok {
		name = a
	}
	if b, ok := certBase[name]; ok && c == HostKey {
		name = b
	}
	i := slices.IndexFunc(catalog[c], func(a Algorithm) bool { return a.Name == name })
	if i < 0 {
		return Algorithm{}, false
	}
	return catalog[c][i], true
}

// Get returns the list of category c in s.
func Get(s *config.CryptoSettings, c Category) []string {
	switch c {
	case KeyExchange:
		return s.KeyExchanges
	case Cipher:
		return s.Ciphers
	case MAC:
		return s.MACs
	case HostKey:
		return s.HostKeys
	}
	return nil
}

// Set stores names as the list of category c in s.
func Set(s *config.CryptoSettings, c Category, names []string) {
	switch c {
	case KeyExchange:
		s.KeyExchanges = names
	case Cipher:
		s.Ciphers = names
	case MAC:
		s.MACs = names
	case HostKey:
		s.HostKeys = names
	}
}

// ordered returns the names of c that are in the catalog, in its order.
func ordered(c Category, names []string) []string {
	var out []string
	for _, a := range catalog[c] {
		if slices.Contains(names, a.Name) {
			out = append(out, a.Name)
		}
	}
	return out
}

// mldsa returns the ML-DSA host key algorithms of this build, if any.
func mldsa() []string {
	var out []string
	for _, a := range catalog[HostKey] {
		if strings.HasPrefix(a.Name, "ssh-mldsa") {
			out = append(out, a.Name)
		}
	}
	return out
}

// Defaults are the algorithms x/crypto offers when none are configured,
// as host key algorithms without their certificate variants.
func Defaults() *config.CryptoSettings {
	return &config.CryptoSettings{
		KeyExchanges: ordered(KeyExchange, []string{
			ssh.KeyExchangeMLKEM768X25519, ssh.KeyExchangeCurve25519,
			ssh.KeyExchangeECDHP256, ssh.KeyExchangeECDHP384, ssh.KeyExchangeECDHP521,
			ssh.KeyExchangeDH14SHA256, ssh.InsecureKeyExchangeDH14SHA1,
		}),
		Ciphers: ordered(Cipher, lists(ssh.SupportedAlgorithms(), Cipher)),
		MACs: ordered(MAC, []string{
			ssh.HMACSHA256ETM, ssh.HMACSHA512ETM, ssh.HMACSHA256, ssh.HMACSHA512,
			ssh.HMACSHA1, ssh.InsecureHMACSHA196,
		}),
		HostKeys: ordered(HostKey, append([]string{
			ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSA, ssh.KeyAlgoED25519,
		}, mldsa()...)),
	}
}

// Modern allows only current algorithms: hybrid post-quantum and
// Curve25519 key exchange, AEAD ciphers, encrypt-then-MAC and SHA-2
// signatures.
func Modern() *config.CryptoSettings {
	return &config.CryptoSettings{
		KeyExchanges: ordered(KeyExchange, []string{ssh.KeyExchangeMLKEM768X25519, ssh.KeyExchangeCurve25519}),
		Ciphers:      ordered(Cipher, []string{ssh.CipherChaCha20Poly1305, ssh.CipherAES256GCM, ssh.CipherAES128GCM}),
		MACs:         ordered(MAC, []string{ssh.HMACSHA512ETM, ssh.HMACSHA256ETM}),
		HostKeys: ordered(HostKey, append([]string{
			ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
		}, mldsa()...)),
	}
}

// SameSet reports whether a and b allow the same algorithms, in any order.
func SameSet(a, b *config.CryptoSettings) bool {
	for _, c := range Categories {
		x, y := ordered(c, Get(a, c)), ordered(c, Get(b, c))
		if !slices.Equal(x, y) {
			return false
		}
	}
	return true
}

// pinnedAlgos are the host key algorithms that can verify a key of the
// given type.
func pinnedAlgos(keyType string) []string {
	if b, ok := certBase[keyType]; ok {
		keyType = b
	}
	if keyType == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	return []string{keyType}
}

// apply puts the allowed algorithms of s into cfg. With a pinned key type,
// that type is preferred, so a server with several host keys shows the
// pinned one; if s allows no algorithm for it, apply fails.
func apply(cfg *ssh.ClientConfig, s *config.CryptoSettings, pinnedType string) error {
	if s == nil {
		return nil
	}
	for _, c := range Categories {
		if len(ordered(c, Get(s, c))) == 0 {
			return fmt.Errorf("your encryption settings allow no %s that go-ssh supports; choose one in the encryption settings", c.Noun())
		}
	}
	cfg.KeyExchanges = ordered(KeyExchange, s.KeyExchanges)
	cfg.Ciphers = ordered(Cipher, s.Ciphers)
	cfg.MACs = ordered(MAC, s.MACs)

	hostKeys := ordered(HostKey, s.HostKeys)
	var first []string
	if pinnedType != "" {
		for _, a := range pinnedAlgos(pinnedType) {
			if slices.Contains(hostKeys, a) {
				first = append(first, a)
			}
		}
		if len(first) == 0 {
			return &AlgorithmError{Category: HostKey, Pinned: pinnedType, Allowed: hostKeys}
		}
	}
	var algos []string
	algos = append(algos, first...)
	for _, h := range hostKeys {
		algos = append(algos, certs[h]...)
	}
	for _, h := range hostKeys {
		if !slices.Contains(first, h) {
			algos = append(algos, h)
		}
	}
	cfg.HostKeyAlgorithms = algos
	return nil
}

// AlgorithmError is a connection failure because the client and the server
// have no algorithm of a category in common.
type AlgorithmError struct {
	Category Category
	// Allowed are the algorithms go-ssh offered.
	Allowed []string
	// ServerOffers are the algorithms the server offered.
	ServerOffers []string
	// Disabled are the algorithms the server offered that go-ssh supports
	// but the encryption settings do not allow.
	Disabled []Algorithm
	// Pinned, if set, is the type of the saved host key that no allowed
	// host key algorithm can verify; the server was not contacted.
	Pinned string
}

func (e *AlgorithmError) Error() string {
	noun := e.Category.Noun()
	if e.Pinned != "" {
		return fmt.Sprintf("The saved host key of this server is %s, which your encryption settings do not allow. "+
			"Allow %s in the encryption settings, or delete the saved connection to accept a new key.",
			e.Pinned, strings.Join(pinnedAlgos(e.Pinned), " or "))
	}
	if len(e.Disabled) > 0 {
		names := make([]string, len(e.Disabled))
		legacy := true
		for i, a := range e.Disabled {
			names[i] = a.Name
			if a.Legacy {
				names[i] += " (legacy, insecure)"
			} else {
				legacy = false
			}
		}
		allow := "Allow one of them"
		if len(names) == 1 {
			allow = "Allow it"
		}
		msg := fmt.Sprintf("No common %s with the server: it offers %s, which your encryption settings do not allow. "+
			"%s in the encryption settings.", noun, strings.Join(names, ", "), allow)
		if legacy {
			msg += " The server only supports legacy algorithms; consider updating it."
		}
		return msg
	}
	if len(e.ServerOffers) == 0 {
		return fmt.Sprintf("No common %s with the server: it offers none.", noun)
	}
	return fmt.Sprintf("No common %s with the server: it offers %s, which go-ssh does not support.",
		noun, strings.Join(e.ServerOffers, ", "))
}

// algorithmError explains a failed negotiation, or returns nil for one that
// is not about a category of the settings (compression).
func algorithmError(ne *ssh.AlgorithmNegotiationError) *AlgorithmError {
	var c Category
	switch w := ne.What; {
	case w == "key exchange":
		c = KeyExchange
	case w == "host key":
		c = HostKey
	case strings.HasSuffix(w, "cipher"):
		c = Cipher
	case strings.HasSuffix(w, "MAC"):
		c = MAC
	default:
		return nil
	}
	e := &AlgorithmError{Category: c}
	display := func(list []string) []string {
		var out []string
		for _, n := range list {
			if pseudo(n) {
				continue
			}
			if a, ok := find(c, n); ok {
				n = a.Name
			}
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
		return out
	}
	e.Allowed = display(ne.SupportedAlgorithms)
	e.ServerOffers = display(ne.RequestedAlgorithms)
	for _, n := range e.ServerOffers {
		if a, ok := find(c, n); ok && !slices.Contains(e.Allowed, a.Name) {
			e.Disabled = append(e.Disabled, a)
		}
	}
	return e
}
