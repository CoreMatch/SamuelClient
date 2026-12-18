package main

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"io"
	"log"
	"os"

	ipc "github.com/CoreMatch/SamuelClient/desktopipc"
)

func main() {
	if len(os.Args) == 6 && os.Args[1] == "--verify" {
		if err := ipc.CheckArtifact(os.Args[2], os.Args[3], os.Args[4], os.Args[5]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) != 5 {
		log.Fatal("usage: signpeer [--verify] binary product version platform < private-key.pem")
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
	block, _ := pem.Decode(data)
	if err != nil || block == nil {
		log.Fatal("missing PKCS8 key")
	}
	raw, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := raw.(ed25519.PrivateKey)
	if err != nil || !ok {
		log.Fatal("expected Ed25519 key")
	}
	f, err := os.OpenFile(os.Args[1], os.O_RDWR, 0)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err = ipc.Seal(f, os.Args[2], os.Args[3], os.Args[4], key); err != nil {
		log.Fatal(err)
	}
}
