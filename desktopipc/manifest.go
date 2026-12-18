// Package desktopipc authenticates local SamuelClient and Arena peers.
package desktopipc

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"runtime"
)

const Launcher = "SamuelClient"
const Arena = "MatchCoreArena"
const marker = "HApeer01"
const footer = 4 + len(marker) + ed25519.SignatureSize

var ErrTrust = errors.New("请安装同一渠道的官方签名版 SamuelClient 和 MatchCore Arena")
var ErrVersion = errors.New("请更新 SamuelClient 和 MatchCore Arena")
var ErrMissing = errors.New("请打开 SamuelClient 并登录，然后重试。")
var ErrStorage = errors.New("请在 SamuelClient 检查本地会话文件并重试")
var versionPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9.+_-]{0,79}$")

type Manifest struct {
	Product  string `json:"product"`
	Version  string `json:"version"`
	Platform string `json:"platform"`
	Channel  string `json:"channel"`
	Protocol int    `json:"protocol"`
	Digest   string `json:"sha256"`
}

func digest(f *os.File, n int64) (string, error) {
	hash := sha256.New()
	if _, err := io.CopyN(hash, io.NewSectionReader(f, 0, n), n); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Seal appends a signed manifest after the executable image. Run after all
// stripping and before calculating OTA hashes. The private key stays offline.
func Seal(f *os.File, product, version, platform string, key ed25519.PrivateKey) error {
	return seal(f, product, version, platform, key, pinnedKey, Channel)
}
func seal(f *os.File, product, version, platform string, key ed25519.PrivateKey, pin, channel string) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || product != Launcher && product != Arena || !versionPattern.MatchString(version) || platform != "linux-amd64" && platform != "windows-amd64" || hex.EncodeToString(key.Public().(ed25519.PublicKey)) != pin {
		return ErrTrust
	}
	var tail [len(marker)]byte
	if _, err = f.ReadAt(tail[:], info.Size()-int64(len(marker))); err == nil && string(tail[:]) == marker {
		return ErrTrust
	}
	sum, err := digest(f, info.Size())
	if err != nil {
		return err
	}
	body, _ := json.Marshal(Manifest{product, version, platform, channel, 1, sum})
	sig := ed25519.Sign(key, body)
	record := append(body, sig...)
	record = binary.BigEndian.AppendUint32(record, uint32(len(body)))
	record = append(record, marker...)
	if _, err = f.WriteAt(record, info.Size()); err != nil {
		return err
	}
	return f.Sync()
}

func Verify(f *os.File, product string) (Manifest, error) {
	return verify(f, product, pinnedKey, runtime.GOOS+"-"+runtime.GOARCH)
}

// CheckArtifact verifies final release bytes before packaging or applying OTA.
func CheckArtifact(path, product, version, platform string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	m, err := verify(f, product, pinnedKey, platform)
	if err != nil {
		return err
	}
	if version != "" && m.Version != version {
		return ErrVersion
	}
	return nil
}

func verify(f *os.File, product, key, platform string) (Manifest, error) {
	var empty Manifest
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= int64(footer) {
		return empty, ErrTrust
	}
	var tail [footer]byte
	offset := info.Size() - int64(footer)
	if _, err = f.ReadAt(tail[:], offset); err != nil || string(tail[68:]) != marker {
		return empty, ErrTrust
	}
	size := int64(binary.BigEndian.Uint32(tail[64:]))
	if size <= 0 || size > 1024 || size >= offset {
		return empty, ErrTrust
	}
	body := make([]byte, size)
	pub, _ := hex.DecodeString(key)
	if _, err = f.ReadAt(body, offset-size); err != nil || !ed25519.Verify(pub, body, tail[:64]) {
		return empty, ErrTrust
	}
	var m Manifest
	if json.Unmarshal(body, &m) != nil || m.Product != product || m.Platform != platform || m.Channel != Channel || !versionPattern.MatchString(m.Version) {
		return empty, ErrTrust
	}
	if m.Protocol != 1 {
		return empty, ErrVersion
	}
	sum, err := digest(f, offset-size)
	if err != nil || sum != m.Digest {
		return empty, ErrTrust
	}
	return m, nil
}
