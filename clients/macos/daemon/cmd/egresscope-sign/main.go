package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Rhythmicc/Egresscope/clients/core/authorize"
)

func main() {
	var (
		binPath string
		buildNo int
		keyPath string
		sigOut  string
		pubOut  string
		verify  bool
		sigIn   string
		pubIn   string
	)
	flag.StringVar(&binPath, "bin", "", "path to codesigned egresscoped binary")
	flag.IntVar(&buildNo, "build", 0, "positive monotonic build number")
	flag.StringVar(&keyPath, "key", "", "Ed25519 signing key file (or EGRESSCOPE_SIGNING_KEY env)")
	flag.StringVar(&sigOut, "sig-out", "", "output path for egresscoped.sig")
	flag.StringVar(&pubOut, "pub-out", "", "output path for egresscoped.pub")
	flag.BoolVar(&verify, "verify", false, "verify binary against signature and public key")
	flag.StringVar(&sigIn, "sig", "", "signature file path for -verify")
	flag.StringVar(&pubIn, "pub", "", "public key file path for -verify")
	flag.Parse()

	if binPath == "" {
		fmt.Fprintln(os.Stderr, "error: -bin is required")
		os.Exit(2)
	}

	if verify {
		if sigIn == "" || pubIn == "" {
			fmt.Fprintln(os.Stderr, "error: -sig and -pub are required with -verify")
			os.Exit(2)
		}
		sigBytes, err := os.ReadFile(sigIn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read sig: %v\n", err)
			os.Exit(1)
		}
		pubBytes, err := os.ReadFile(pubIn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read pub: %v\n", err)
			os.Exit(1)
		}
		verifiedBuild, err := authorize.VerifyBinaryFile(binPath, string(sigBytes), pubBytes)
		if err != nil {
			fmt.Fprintf(os.Stderr, "verify failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("verified ok (build=%d)\n", verifiedBuild)
		return
	}

	if buildNo <= 0 || sigOut == "" || pubOut == "" {
		fmt.Fprintln(os.Stderr, "error: -build, -sig-out, and -pub-out are required")
		os.Exit(2)
	}
	priv, _, err := authorize.GenerateOrLoadSigningKey(keyPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load signing key: %v\n", err)
		os.Exit(1)
	}
	sigText, pubHex, err := authorize.SignBinaryFile(binPath, buildNo, priv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sign failed: %v\n", err)
		os.Exit(1)
	}
	for _, out := range []struct {
		path string
		body string
	}{
		{sigOut, sigText},
		{pubOut, pubHex},
	} {
		if err := os.MkdirAll(filepath.Dir(out.path), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "mkdir %s: %v\n", filepath.Dir(out.path), err)
			os.Exit(1)
		}
		if err := os.WriteFile(out.path, []byte(out.body), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write %s: %v\n", out.path, err)
			os.Exit(1)
		}
	}
	fmt.Printf("signed %s (build=%d)\n", binPath, buildNo)
}
