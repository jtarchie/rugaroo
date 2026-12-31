package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"
)

// StoredText is build's answer for text, from the user cache directory (rugaroo/pkg) when this compiler gave it before. build must read
// nothing else: the key is the compiler's own hash, kind and text, so there is no other input whose change it could miss
// (decision 636). It is on when the inference cache is, and RUGAROO_NO_OUTPUT_CACHE turns it off. A failed build is not kept.
func StoredText(kind string, text []byte, build func() ([]byte, error)) ([]byte, error) {
	env, id := loadEnv(), ""
	base, err := os.UserCacheDir()
	if inferCacheOn.Load() && !env.NoOutputCache && err == nil {
		id = binaryID()
	}
	if id == "" {
		return build()
	}
	h := sha256.New()
	_, _ = h.Write([]byte(id + "\n" + kind + "\n"))
	_, _ = h.Write(text)
	path := filepath.Join(base, "rugaroo", "pkg", hex.EncodeToString(h.Sum(nil))[:32])
	out, err := os.ReadFile(path) //nolint:gosec // under the user cache dir
	if err == nil {
		now := time.Now()
		_ = os.Chtimes(path, now, now) // the mtime is the last use, which evictLRU keeps longest
		return out, nil
	}
	out, err = build()
	if err != nil {
		return nil, err
	}
	writeAtomic(path, out)
	evictLRU(filepath.Dir(path), env.cacheMax()/4, path)
	return out, nil
}
