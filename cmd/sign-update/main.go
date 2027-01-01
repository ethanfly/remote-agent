// Command sign-update generates Ed25519 keypairs and signs agentd release
// artifacts into manifest-<os>-<arch>.json for verified self-updates.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethanfly/remote-agent/proto"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "Usage: sign-update <keygen|sign> [flags]")
		os.Exit(1)
	}
	switch os.Args[1] {
	case "keygen":
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			panic(err)
		}
		fmt.Printf("AGENT_UPDATE_PUBKEY=%s\n", hex.EncodeToString(pub))
		fmt.Printf("AGENT_UPDATE_PRIVKEY=%s\n", hex.EncodeToString(priv))
	case "sign":
		fs := flag.NewFlagSet("sign", flag.ExitOnError)
		filePath := fs.String("file", "", "Path to agentd binary")
		privHex := fs.String("privkey", "", "Hex-encoded Ed25519 private key")
		privFile := fs.String("privkey-file", "", "Read a hex-encoded Ed25519 key from a protected file instead of the command line")
		version := fs.String("version", "", "Release version")
		osName := fs.String("os", "windows", "Target OS")
		arch := fs.String("arch", "amd64", "Target arch")
		notes := fs.String("notes", "", "Release notes")
		outDir := fs.String("out", "", "Output directory for manifest JSON")
		_ = fs.Parse(os.Args[2:])
		if *filePath == "" || *version == "" || (*privHex == "") == (*privFile == "") {
			fmt.Fprintln(os.Stderr, "Error: supply --file, --version and exactly one of --privkey-file or --privkey")
			os.Exit(1)
		}
		name := proto.AgentBinaryName(*osName, *arch)
		if filepath.Base(*filePath) != name {
			fmt.Fprintln(os.Stderr, "Error: the public download endpoint expects", name)
			os.Exit(1)
		}
		if *privFile != "" {
			key, err := os.ReadFile(*privFile)
			if err != nil {
				fmt.Fprintln(os.Stderr, "Error: cannot read signing key file")
				os.Exit(1)
			}
			*privHex = strings.TrimSpace(string(key))
		}
		privBytes, err := hex.DecodeString(*privHex)
		if err != nil || len(privBytes) != ed25519.PrivateKeySize {
			fmt.Fprintln(os.Stderr, "Error: invalid Ed25519 private key")
			os.Exit(1)
		}
		raw, err := os.ReadFile(*filePath)
		if err != nil {
			panic(err)
		}
		sum := sha256.Sum256(raw)
		sig := ed25519.Sign(ed25519.PrivateKey(privBytes), sum[:])
		manifest := proto.UpdateManifest{
			Version:          *version,
			OS:               *osName,
			Arch:             *arch,
			Filename:         name,
			Size:             int64(len(raw)),
			SHA256:           hex.EncodeToString(sum[:]),
			SignatureEd25519: hex.EncodeToString(sig),
			DownloadURL:      "/api/v1/agent/download/" + name,
			Notes:            *notes,
			PublishedAt:      time.Now().UTC().Format(time.RFC3339),
		}
		b, _ := json.MarshalIndent(manifest, "", "  ")
		if *outDir != "" {
			_ = os.MkdirAll(*outDir, 0o755)
			outPath := filepath.Join(*outDir, fmt.Sprintf("manifest-%s-%s.json", *osName, *arch))
			if err := os.WriteFile(outPath, b, 0o644); err != nil {
				panic(err)
			}
			fmt.Printf("Wrote %s\n", outPath)
		} else {
			fmt.Println(string(b))
		}
	default:
		fmt.Fprintln(os.Stderr, "Usage: sign-update <keygen|sign> [flags]")
		os.Exit(1)
	}
}
