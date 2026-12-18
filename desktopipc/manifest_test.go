package desktopipc

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestManifest(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("binary")
	if _, err = Verify(f, Arena); err == nil {
		t.Fatal("unsigned")
	}
	public, private, _ := ed25519.GenerateKey(nil)
	if Seal(f, Arena, "v1", "linux-amd64", private) == nil {
		t.Fatal("foreign key")
	}
	key := hex.EncodeToString(public)
	hash, _ := digest(f, 6)
	body, _ := json.Marshal(Manifest{Arena, "v1", "linux-amd64", Channel, 1, hash})
	sig := ed25519.Sign(private, body)
	f.Write(body)
	f.Write(sig)
	binary.Write(f, binary.BigEndian, uint32(len(body)))
	f.WriteString(marker)
	if _, err = verify(f, Arena, key, "linux-amd64"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][3]string{{Launcher, key, "linux-amd64"}, {Arena, pinnedKey, "linux-amd64"}, {Arena, key, "windows-amd64"}} {
		if _, err = verify(f, tc[0], tc[1], tc[2]); err == nil {
			t.Fatal("accepted wrong identity")
		}
	}
	f.WriteAt([]byte("X"), 0)
	if _, err = verify(f, Arena, key, "linux-amd64"); err == nil {
		t.Fatal("modified executable")
	}
}
