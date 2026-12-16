package github

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// testKey is generated once: RSA key generation takes a moment.
var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

func TestParsePrivateKey(t *testing.T) {
	key := testKey()
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalPKCS8PrivateKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	pemOf := func(typ string, der []byte) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
	}
	for _, tc := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"PKCS #1, as GitHub generates it", pemOf("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key)), true},
		{"PKCS #8", pemOf("PRIVATE KEY", pkcs8), true},
		{"not PEM", []byte("Iv23liabcdef"), false},
		{"a certificate", pemOf("CERTIFICATE", []byte{1, 2, 3}), false},
		{"broken PKCS #1", pemOf("RSA PRIVATE KEY", []byte{1, 2, 3}), false},
		{"an ECDSA key", pemOf("PRIVATE KEY", ecDER), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePrivateKey(tc.data)
			if !tc.ok {
				if !errors.Is(err, ErrPrivateKey) {
					t.Fatalf("err = %v, want ErrPrivateKey", err)
				}
				return
			}
			if err != nil || !got.Equal(key) {
				t.Fatalf("got %v, %v", got != nil, err)
			}
		})
	}
}

// verifyJWT checks the signature of a JWT with the test key and returns
// its header and claims.
func verifyJWT(t *testing.T, jwt string) (header map[string]string, claims map[string]any) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT %q has %d parts", jwt, len(parts))
	}
	enc := base64.RawURLEncoding
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&testKey().PublicKey, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("signature: %v", err)
	}
	for i, out := range []any{&header, &claims} {
		data, err := enc.DecodeString(parts[i])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(err)
		}
	}
	return header, claims
}

func TestJWT(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	a := &App{ClientID: "Iv23liTest", Key: testKey(), Now: func() time.Time { return now }}
	jwt, err := a.JWT()
	if err != nil {
		t.Fatal(err)
	}
	header, claims := verifyJWT(t, jwt)
	if header["alg"] != "RS256" || header["typ"] != "JWT" {
		t.Errorf("header = %v", header)
	}
	if claims["iss"] != "Iv23liTest" || claims["iat"] != float64(now.Unix()-60) || claims["exp"] != float64(now.Unix()+540) {
		t.Errorf("claims = %v", claims)
	}
	if _, err := (&App{Key: testKey()}).JWT(); err == nil {
		t.Error("JWT without a client ID: no error")
	}
}

// fakeApp serves POST /app/installations/{id}/access_tokens.
type fakeApp struct {
	t       *testing.T
	mu      sync.Mutex
	calls   int
	bodies  []string
	expires time.Time
}

func (f *fakeApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method != http.MethodPost || r.URL.Path != "/app/installations/42/access_tokens" {
		http.NotFound(w, r)
		return
	}
	jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		f.t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
	}
	if _, claims := verifyJWT(f.t, jwt); claims["iss"] != "Iv23liTest" {
		f.t.Errorf("iss = %v", claims["iss"])
	}
	body, _ := io.ReadAll(r.Body)
	f.calls++
	f.bodies = append(f.bodies, string(body))
	w.WriteHeader(http.StatusCreated)
	_ = json.MarshalWrite(w, Token{Token: "ghs_" + string(rune('a'+f.calls)), ExpiresAt: f.expires})
}

func newFakeApp(t *testing.T, now *time.Time) (*fakeApp, *App) {
	f := &fakeApp{t: t, expires: now.Add(time.Hour)}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, &App{ClientID: "Iv23liTest", Key: testKey(), BaseURL: srv.URL, HTTP: srv.Client(), Now: func() time.Time { return *now }}
}

func TestInstallationToken(t *testing.T) {
	now := time.Now()
	f, a := newFakeApp(t, &now)
	tok, err := a.InstallationToken(t.Context(), 42, TokenOptions{RepositoryIDs: []int64{7}, Permissions: map[string]string{"contents": "read"}})
	if err != nil {
		t.Fatal(err)
	}
	if tok.Token != "ghs_b" || !tok.ExpiresAt.Equal(f.expires) {
		t.Errorf("token = %+v", tok)
	}
	if f.bodies[0] != `{"repository_ids":[7],"permissions":{"contents":"read"}}` {
		t.Errorf("body = %s", f.bodies[0])
	}
	if _, err := a.InstallationToken(t.Context(), 43, TokenOptions{}); !errors.Is(err, ErrAPI) {
		t.Errorf("unknown installation: err = %v, want ErrAPI", err)
	}
}

func TestInstallationCachesTheToken(t *testing.T) {
	now := time.Now()
	f, a := newFakeApp(t, &now)
	for range 3 {
		c, err := a.Installation(t.Context(), 42)
		if err != nil {
			t.Fatal(err)
		}
		if c.Token != "ghs_b" || c.BaseURL != a.BaseURL {
			t.Fatalf("client = %+v", c)
		}
	}
	if f.calls != 1 || f.bodies[0] != "{}" {
		t.Fatalf("%d calls, bodies %q; want 1 call with {}", f.calls, f.bodies)
	}
	now = now.Add(56 * time.Minute) // less than 5 minutes left
	c, err := a.Installation(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if f.calls != 2 || c.Token != "ghs_c" {
		t.Errorf("%d calls, token %q: the token was not renewed", f.calls, c.Token)
	}
}
