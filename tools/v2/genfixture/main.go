// Command genfixture writes the synthetic SNMP and Prometheus fixtures of
// fixtures/v2. They are made without any input and hold reserved addresses
// only; no value comes from a real device.
//
//	go run ./tools/v2/genfixture          write the files
//	go run ./tools/v2/genfixture --check  fail when one is out of date
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

type file struct {
	path string
	body []byte
}

func fixtures() []file {
	return []file{
		{"fixtures/v2/b1-snmp/synthetic-cisco-stack.snmprec", ciscoStack()},
		{"fixtures/v2/b1-snmp/synthetic-cisco-access.snmprec", accessSwitch()},
		{"fixtures/v2/b1-snmp/synthetic-hillstone.snmprec", hillstone()},
		{"fixtures/v2/b0-prometheus/metrics.om", promHistory()},
		{"fixtures/v2/b2-infra/metrics.om", promInfra()},
	}
}

func main() {
	check := flag.Bool("check", false, "compare instead of writing")
	flag.Parse()
	if flag.NArg() > 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(".", *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(root string, check bool) error {
	for _, f := range fixtures() {
		path := filepath.Join(root, filepath.FromSlash(f.path))
		if !check {
			if err := os.WriteFile(path, f.body, 0o644); err != nil {
				return err
			}
			continue
		}
		have, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(have, f.body) {
			return fmt.Errorf("%s is out of date: go run ./tools/v2/genfixture", f.path)
		}
	}
	return nil
}
