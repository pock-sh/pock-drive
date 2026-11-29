package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// WebAuthn (passkeys) without a library: the drive only needs the "none"
// attestation registration ceremony and the assertion (sign-in) ceremony,
// with ES256 and Ed25519 keys, so it verifies those itself:
//
//   - clientDataJSON: type, the single-use challenge, origin (the drive's
//     configured public origin) and no cross-origin embedding;
//   - authenticatorData: rpIdHash (SHA-256 of the drive's relying-party id),
//     the user-present flag, the signature counter, and at registration the
//     attested credential (id and COSE public key) the key is taken from;
//   - at sign-in, the signature over authenticatorData || SHA-256(clientDataJSON).
//
// Attestation statements are not checked (the drive asks for none), so the
// drive trusts the key the authenticator reports, not who made it.

const (
	webauthnChallengeTTL = 5 * time.Minute

	authDataUP = 0x01 // user present
	authDataAT = 0x40 // attested credential data included
	authDataED = 0x80 // extension data included

	coseAlgES256 = -7
	coseAlgEdDSA = -8
)

// publicBase is the drive's public URL: Service.PublicURL, else DRIVE_PUBLIC_URL.
func (s *Service) publicBase() string {
	if u := strings.TrimRight(strings.TrimSpace(s.PublicURL), "/"); u != "" {
		return u
	}
	return s.serverPublicURL()
}

// webauthnRPID is the relying-party id: the host of the drive's public URL.
// It does not come from the request, so a forged Host header can't move it.
func (s *Service) webauthnRPID() string {
	u, err := url.Parse(s.publicBase())
	if err != nil || u.Hostname() == "" {
		return "localhost"
	}
	return strings.ToLower(u.Hostname())
}

// webauthnOrigins are the origins a ceremony may run on: the drive's public
// origin, and its web front end's when that is the relying-party id or one of
// its subdomains (a browser refuses the rp id anywhere else).
func (s *Service) webauthnOrigins() []string {
	rp := s.webauthnRPID()
	out := []string{}
	if o := normOrigin(s.publicBase()); o != "" {
		out = append(out, o)
	}
	if web := strings.TrimSpace(s.WebURL); web != "" {
		if u, err := url.Parse(web); err == nil {
			h := strings.ToLower(u.Hostname())
			if h == rp || strings.HasSuffix(h, "."+rp) {
				if o := normOrigin(web); o != "" {
					out = append(out, o)
				}
			}
		}
	}
	return out
}

// normOrigin reduces a URL to scheme://host[:port], lower case, without a
// default port; "" when it has no scheme or host.
func normOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		return scheme + "://" + host + ":" + port
	}
	return scheme + "://" + host
}

type webauthnClientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

var errPasskeyFailed = errf(ErrUnauthorized, "passkey sign-in failed")

// parseClientData checks clientDataJSON's type and origin and returns it.
func (s *Service) parseClientData(raw []byte, wantType string) (*webauthnClientData, error) {
	var cd webauthnClientData
	if err := json.Unmarshal(raw, &cd); err != nil || cd.Type != wantType || cd.Challenge == "" {
		return nil, errf(ErrInvalid, "client data is not a "+wantType+" response")
	}
	if cd.CrossOrigin {
		return nil, errf(ErrForbidden, "passkeys can't be used from an embedded page")
	}
	got := normOrigin(cd.Origin)
	for _, o := range s.webauthnOrigins() {
		if got != "" && got == o {
			return &cd, nil
		}
	}
	return nil, errf(ErrForbidden, "the passkey ceremony ran on an origin this drive does not serve")
}

// newWebauthnChallenge stores a fresh challenge and clears expired ones.
func (s *Service) newWebauthnChallenge(ctx context.Context, userID, kind, rpID string) (string, error) {
	now := time.Now()
	_, _ = s.DB.Exec(ctx, `DELETE FROM webauthn_challenges WHERE expires_at < $1`, now.Unix())
	ch := fedRandomToken(32)
	if _, err := s.DB.Exec(ctx, `INSERT INTO webauthn_challenges (challenge, user_id, kind, rp_id, expires_at) VALUES ($1,$2,$3,$4,$5)`,
		ch, userID, kind, rpID, now.Add(webauthnChallengeTTL).Unix()); err != nil {
		return "", err
	}
	return ch, nil
}

// takeWebauthnChallenge consumes a challenge (once, whatever happens next)
// and returns who it was issued to and for which relying-party id.
func (s *Service) takeWebauthnChallenge(ctx context.Context, challenge, kind string) (userID, rpID string, err error) {
	var exp int64
	err = s.DB.QueryRow(ctx, `DELETE FROM webauthn_challenges WHERE challenge = $1 AND kind = $2 RETURNING user_id, rp_id, expires_at`,
		challenge, kind).Scan(&userID, &rpID, &exp)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && exp < time.Now().Unix() {
		return "", "", errf(ErrUnauthorized, "unknown or expired passkey challenge; start again")
	}
	if err != nil {
		return "", "", err
	}
	if rpID != s.webauthnRPID() {
		return "", "", errf(ErrUnauthorized, "the drive's address changed during the passkey ceremony; start again")
	}
	return userID, rpID, nil
}

type authenticatorData struct {
	flags     byte
	signCount uint32
	credID    []byte
	coseKey   map[any]any
}

// parseAuthenticatorData checks rpIdHash and the user-present flag, and reads
// the attested credential when there is one.
func parseAuthenticatorData(b []byte, rpID string) (*authenticatorData, error) {
	if len(b) < 37 {
		return nil, errf(ErrInvalid, "authenticator data is too short")
	}
	want := sha256.Sum256([]byte(rpID))
	if !bytes.Equal(b[:32], want[:]) {
		return nil, errf(ErrForbidden, "the passkey belongs to another site")
	}
	ad := &authenticatorData{flags: b[32], signCount: binary.BigEndian.Uint32(b[33:37])}
	if ad.flags&authDataUP == 0 {
		return nil, errf(ErrForbidden, "the authenticator did not confirm user presence")
	}
	rest := b[37:]
	if ad.flags&authDataAT != 0 {
		if len(rest) < 18 {
			return nil, errf(ErrInvalid, "attested credential data is truncated")
		}
		n := int(binary.BigEndian.Uint16(rest[16:18]))
		rest = rest[18:]
		if n == 0 || n > 1023 || len(rest) < n {
			return nil, errf(ErrInvalid, "bad credential id in authenticator data")
		}
		ad.credID, rest = rest[:n], rest[n:]
		r := &cborReader{b: rest}
		v, err := r.value()
		if err != nil {
			return nil, errf(ErrInvalid, "bad credential public key in authenticator data")
		}
		key, ok := v.(map[any]any)
		if !ok {
			return nil, errf(ErrInvalid, "bad credential public key in authenticator data")
		}
		ad.coseKey, rest = key, rest[r.i:]
	}
	if ad.flags&authDataED != 0 {
		r := &cborReader{b: rest}
		if _, err := r.value(); err != nil {
			return nil, errf(ErrInvalid, "bad extension data in authenticator data")
		}
		rest = rest[r.i:]
	}
	if len(rest) != 0 {
		return nil, errf(ErrInvalid, "trailing bytes in authenticator data")
	}
	return ad, nil
}

// coseToSPKI turns a COSE_Key (ES256 on P-256, or Ed25519) into the
// algorithm and the DER SubjectPublicKeyInfo stored for it.
func coseToSPKI(k map[any]any) (int, []byte, error) {
	kty, _ := k[int64(1)].(int64)
	alg, _ := k[int64(3)].(int64)
	crv, _ := k[int64(-1)].(int64)
	x, _ := k[int64(-2)].([]byte)
	var pub any
	switch {
	case kty == 2 && alg == coseAlgES256 && crv == 1:
		y, _ := k[int64(-3)].([]byte)
		if len(x) != 32 || len(y) != 32 {
			return 0, nil, errf(ErrInvalid, "bad P-256 public key")
		}
		pk, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		if err != nil {
			return 0, nil, errf(ErrInvalid, "bad P-256 public key")
		}
		pub = pk
	case kty == 1 && alg == coseAlgEdDSA && crv == 6:
		if len(x) != ed25519.PublicKeySize {
			return 0, nil, errf(ErrInvalid, "bad Ed25519 public key")
		}
		pub = ed25519.PublicKey(x)
	default:
		return 0, nil, errf(ErrInvalid, "unsupported passkey algorithm (use ES256 or Ed25519)")
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return 0, nil, err
	}
	return int(alg), der, nil
}

// parseAttestationObject returns the authenticator data inside an
// attestationObject. The attestation statement is not verified.
func parseAttestationObject(b []byte) ([]byte, error) {
	r := &cborReader{b: b}
	v, err := r.value()
	if err != nil || r.i != len(b) {
		return nil, errf(ErrInvalid, "attestation object is not valid CBOR")
	}
	m, ok := v.(map[any]any)
	if !ok {
		return nil, errf(ErrInvalid, "attestation object is not a map")
	}
	ad, ok := m["authData"].([]byte)
	if !ok {
		return nil, errf(ErrInvalid, "attestation object has no authData")
	}
	return ad, nil
}

// verifyAssertionSignature checks sig over authData || SHA-256(clientData).
func verifyAssertionSignature(spki, authData, clientData, sig []byte) bool {
	pubAny, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return false
	}
	cdHash := sha256.Sum256(clientData)
	signed := append(append([]byte{}, authData...), cdHash[:]...)
	switch pk := pubAny.(type) {
	case *ecdsa.PublicKey:
		dig := sha256.Sum256(signed)
		return ecdsa.VerifyASN1(pk, dig[:], sig)
	case ed25519.PublicKey:
		return ed25519.Verify(pk, signed, sig)
	}
	return false
}

// ---- A minimal CBOR (RFC 8949) reader for WebAuthn structures ----

var errCBOR = errors.New("invalid cbor")

type cborReader struct {
	b     []byte
	i     int
	depth int
}

func (r *cborReader) head() (major byte, ai byte, arg uint64, err error) {
	if r.i >= len(r.b) {
		return 0, 0, 0, errCBOR
	}
	ib := r.b[r.i]
	r.i++
	major, ai = ib>>5, ib&0x1f
	n := 0
	switch {
	case ai < 24:
		return major, ai, uint64(ai), nil
	case ai == 24:
		n = 1
	case ai == 25:
		n = 2
	case ai == 26:
		n = 4
	case ai == 27:
		n = 8
	default:
		return 0, 0, 0, errCBOR // indefinite lengths are not used by authenticators
	}
	if len(r.b)-r.i < n {
		return 0, 0, 0, errCBOR
	}
	for _, c := range r.b[r.i : r.i+n] {
		arg = arg<<8 | uint64(c)
	}
	r.i += n
	return major, ai, arg, nil
}

func (r *cborReader) value() (any, error) {
	r.depth++
	defer func() { r.depth-- }()
	if r.depth > 16 {
		return nil, errCBOR
	}
	major, ai, arg, err := r.head()
	if err != nil {
		return nil, err
	}
	switch major {
	case 0:
		if arg > math.MaxInt64 {
			return nil, errCBOR
		}
		return int64(arg), nil
	case 1:
		if arg > math.MaxInt64 {
			return nil, errCBOR
		}
		return -1 - int64(arg), nil
	case 2, 3:
		if arg > uint64(len(r.b)-r.i) {
			return nil, errCBOR
		}
		v := r.b[r.i : r.i+int(arg)]
		r.i += int(arg)
		if major == 3 {
			return string(v), nil
		}
		return append([]byte{}, v...), nil
	case 4:
		if arg > uint64(len(r.b)-r.i) {
			return nil, errCBOR
		}
		out := make([]any, 0, arg)
		for range arg {
			v, err := r.value()
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 5:
		if arg > uint64(len(r.b)-r.i) {
			return nil, errCBOR
		}
		out := make(map[any]any, arg)
		for range arg {
			k, err := r.value()
			if err != nil {
				return nil, err
			}
			switch k.(type) {
			case int64, string:
			default:
				return nil, errCBOR
			}
			v, err := r.value()
			if err != nil {
				return nil, err
			}
			out[k] = v
		}
		return out, nil
	case 6:
		return r.value() // a tag: the tagged value
	default: // 7: simple values and floats
		switch {
		case ai == 20:
			return false, nil
		case ai == 21:
			return true, nil
		case ai == 22 || ai == 23:
			return nil, nil
		case ai >= 25 && ai <= 27:
			return nil, nil // a float; nothing here reads one
		}
		return nil, errCBOR
	}
}
