package localkey

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

const (
	ProviderName    = "local"
	masterKeySize   = 32
	saltSize        = 32
	dekSize         = 32
	versionSize     = 4
	hkdfInfoPrefix  = "kumi-keys/local/dek|"
	DefaultRefresh  = 30 * time.Second
	signingFileExt  = ".pem"
	pemPrivateBlock = "PRIVATE KEY"
)

var (
	namePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)
	versionPattern = regexp.MustCompile(`^v([1-9][0-9]{0,8})(\.pem)?$`)
)

type Factory struct{}

func (Factory) Name() string { return ProviderName }

func (Factory) Open(_ context.Context, cfg keys.Config) (keys.Backend, error) {
	return New(cfg.Local.Dir)
}

type Backend struct {
	dir     string
	refresh time.Duration
	now     func() time.Time
	random  io.Reader
	mu      sync.Mutex
	masters map[string]cached[masterRing]
	rings   map[string]cached[[]signingVersion]
}

type cached[T any] struct {
	value    T
	loadedAt time.Time
}

type masterRing struct {
	current  uint32
	versions map[uint32][]byte
}

type signingVersion struct {
	number  int
	version keys.SigningKeyVersion
	private crypto.Signer
}

var _ keys.Backend = (*Backend)(nil)

func New(dir string) (*Backend, error) {
	if dir == "" {
		return nil, keys.Rejectf("KEYS_LOCAL_DIR is required with KEYS_PROVIDER=local")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, keys.Rejectf("KEYS_LOCAL_DIR is not a readable directory")
	}
	return &Backend{
		dir:     dir,
		refresh: DefaultRefresh,
		now:     time.Now,
		random:  rand.Reader,
		masters: map[string]cached[masterRing]{},
		rings:   map[string]cached[[]signingVersion]{},
	}, nil
}

func (b *Backend) Name() string { return ProviderName }

func (b *Backend) GenerateDataKey(_ context.Context, keyRef string, aad []byte) ([]byte, []byte, error) {
	ring, err := b.loadMasters(keyRef)
	if err != nil {
		return nil, nil, err
	}
	wrapped := make([]byte, versionSize+saltSize)
	binary.BigEndian.PutUint32(wrapped, ring.current)
	if _, err = io.ReadFull(b.random, wrapped[versionSize:]); err != nil {
		return nil, nil, keys.Rejectf("read salt: %v", err)
	}
	dek, err := deriveDEK(ring.versions[ring.current], keyRef, ring.current, wrapped[versionSize:], aad)
	if err != nil {
		return nil, nil, err
	}
	return dek, wrapped, nil
}

func (b *Backend) UnwrapDataKey(_ context.Context, keyRef string, wrapped, aad []byte) ([]byte, error) {
	if len(wrapped) != versionSize+saltSize {
		return nil, keys.ErrInvalidCiphertext
	}
	ring, err := b.loadMasters(keyRef)
	if err != nil {
		return nil, err
	}
	version := binary.BigEndian.Uint32(wrapped)
	master, ok := ring.versions[version]
	if !ok {
		return nil, keys.Rejectf("local key %q has no version %d", keyRef, version)
	}
	return deriveDEK(master, keyRef, version, wrapped[versionSize:], aad)
}

func (b *Backend) IsCurrentDataKey(keyRef string, wrapped []byte) bool {
	if len(wrapped) != versionSize+saltSize {
		return false
	}
	ring, err := b.loadMasters(keyRef)
	if err != nil {
		return false
	}
	return binary.BigEndian.Uint32(wrapped) == ring.current
}

func (b *Backend) EnsureRing(_ context.Context, ring string, alg keys.Algorithm) error {
	versions, err := b.loadRing(ring)
	if err != nil {
		return err
	}
	if newest := versions[len(versions)-1].version; newest.Algorithm != alg {
		return keys.Rejectf("local ring %q holds %s keys, want %s", ring, newest.Algorithm, alg)
	}
	return nil
}

func (b *Backend) ListVersions(_ context.Context, ring string) ([]keys.SigningKeyVersion, error) {
	versions, err := b.loadRing(ring)
	if err != nil {
		return nil, err
	}
	out := make([]keys.SigningKeyVersion, 0, len(versions))
	for _, v := range versions {
		out = append(out, v.version)
	}
	return out, nil
}

func (b *Backend) Rotate(_ context.Context, ring string) (keys.SigningKeyVersion, error) {
	return keys.SigningKeyVersion{}, keys.Rejectf("local provider does not rotate ring %q: add the next v<n>.pem to KEYS_LOCAL_DIR", ring)
}

func (b *Backend) Sign(_ context.Context, ring, kid string, signingInput []byte) ([]byte, error) {
	versions, err := b.loadRing(ring)
	if err != nil {
		return nil, err
	}
	for _, v := range versions {
		if v.version.KID == kid {
			return b.signWith(v, signingInput)
		}
	}
	return nil, keys.Rejectf("local ring %q has no key %q", ring, kid)
}

func (b *Backend) signWith(v signingVersion, input []byte) ([]byte, error) {
	switch priv := v.private.(type) {
	case *ecdsa.PrivateKey:
		digest := sha256.Sum256(input)
		r, s, err := ecdsa.Sign(b.random, priv, digest[:])
		if err != nil {
			return nil, keys.Rejectf("sign: %v", err)
		}
		return keys.EncodeES256Signature(r, s)
	case ed25519.PrivateKey:
		return ed25519.Sign(priv, input), nil
	default:
		return nil, keys.Rejectf("unsupported private key type %T", v.private)
	}
}

func (b *Backend) loadMasters(name string) (masterRing, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if hit, ok := b.masters[name]; ok && b.now().Sub(hit.loadedAt) < b.refresh {
		return hit.value, nil
	}
	ring, err := b.readMasters(name)
	if err != nil {
		return masterRing{}, err
	}
	b.masters[name] = cached[masterRing]{value: ring, loadedAt: b.now()}
	return ring, nil
}

func (b *Backend) readMasters(name string) (masterRing, error) {
	files, err := b.listVersionFiles(name, false)
	if err != nil {
		return masterRing{}, err
	}
	ring := masterRing{versions: map[uint32][]byte{}}
	for number, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			return masterRing{}, keys.Rejectf("read local key %q v%d", name, number)
		}
		master, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(raw)))
		if err != nil || len(master) != masterKeySize {
			return masterRing{}, keys.Rejectf("local key %q v%d must hold the base64 of %d random bytes", name, number, masterKeySize)
		}
		version := uint32(number)
		ring.versions[version] = master
		ring.current = max(ring.current, version)
	}
	return ring, nil
}

func (b *Backend) loadRing(name string) ([]signingVersion, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if hit, ok := b.rings[name]; ok && b.now().Sub(hit.loadedAt) < b.refresh {
		return hit.value, nil
	}
	versions, err := b.readRing(name)
	if err != nil {
		return nil, err
	}
	b.rings[name] = cached[[]signingVersion]{value: versions, loadedAt: b.now()}
	return versions, nil
}

func (b *Backend) readRing(name string) ([]signingVersion, error) {
	files, err := b.listVersionFiles(name, true)
	if err != nil {
		return nil, err
	}
	versions := make([]signingVersion, 0, len(files))
	for number, path := range files {
		v, err := readSigningVersion(path)
		if err != nil {
			return nil, keys.Rejectf("local ring %q v%d: %v", name, number, err)
		}
		v.number = number
		versions = append(versions, v)
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i].number < versions[j].number })
	return versions, nil
}

func readSigningVersion(path string) (signingVersion, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return signingVersion{}, errors.New("unreadable file")
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != pemPrivateBlock {
		return signingVersion{}, errors.New("not a PKCS#8 PEM private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return signingVersion{}, errors.New("not a PKCS#8 private key")
	}
	signer, ok := parsed.(crypto.Signer)
	if !ok {
		return signingVersion{}, errors.New("key cannot sign")
	}
	alg, err := keys.ReadAlgorithm(signer.Public())
	if err != nil {
		return signingVersion{}, err
	}
	kid, err := keys.BuildKeyID(signer.Public())
	if err != nil {
		return signingVersion{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return signingVersion{}, errors.New("unreadable file")
	}
	return signingVersion{
		private: signer,
		version: keys.SigningKeyVersion{KID: kid, Algorithm: alg, PublicKey: signer.Public(), CreatedAt: info.ModTime().UTC()},
	}, nil
}

func (b *Backend) listVersionFiles(name string, signing bool) (map[int]string, error) {
	if !namePattern.MatchString(name) {
		return nil, keys.Rejectf("local key name %q is not valid", name)
	}
	entries, err := os.ReadDir(filepath.Join(b.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, keys.Rejectf("local key %q does not exist in KEYS_LOCAL_DIR", name)
	}
	if err != nil {
		return nil, keys.Rejectf("read local key %q", name)
	}
	files := map[int]string{}
	for _, e := range entries {
		m := versionPattern.FindStringSubmatch(e.Name())
		if m == nil || (m[2] == signingFileExt) != signing {
			continue
		}
		number, _ := strconv.Atoi(m[1])
		files[number] = filepath.Join(b.dir, name, e.Name())
	}
	if len(files) == 0 {
		return nil, keys.Rejectf("local key %q has no v<n> file", name)
	}
	return files, nil
}

func deriveDEK(master []byte, keyRef string, version uint32, salt, aad []byte) ([]byte, error) {
	info := hkdfInfoPrefix + keyRef + "|v" + strconv.FormatUint(uint64(version), 10) + "|" + string(aad)
	dek, err := hkdf.Key(sha256.New, master, salt, info, dekSize)
	if err != nil {
		return nil, keys.Rejectf("derive data key: %v", err)
	}
	return dek, nil
}
