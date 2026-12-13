package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/moroz/reverse-ats/internal/config"
	"github.com/moroz/reverse-ats/internal/secrets"
)

const secretsHelpText = `jobhunt secrets — manage credentials in your OS keyring (never prints secret values)

Usage:
  jobhunt secrets [status | list] [--json]
                                    list known & configured secret keys and their source (env, keyring, unset)
  jobhunt secrets set <KEY>         store a secret in the OS keyring (prompts without echo on TTY, or reads one line from stdin)
  jobhunt secrets delete <KEY>      remove a secret from the OS keyring (alias: unset)
  jobhunt secrets generate-key [--force]
                                    generate a random 32-byte base64url JOBHUNT_SECRET_KEY_BASE directly into the OS keyring (alias: init-key)

Precedence at runtime:
  1. Process environment variables (e.g. mise with age encryption, CI, or shell env)
  2. OS keyring (Linux Secret Service, macOS Keychain, Windows Credential Manager)
`

type secretsStatusPayload struct {
	Service          string           `json:"service"`
	KeyringAvailable bool             `json:"keyringAvailable"`
	KeyringError     string           `json:"keyringError,omitempty"`
	Keys             []secrets.Status `json:"keys"`
}

func cmdSecrets(args []string) error {
	return runSecretsCommand(args, os.Stdin, os.Stdout, os.Stderr)
}

func runSecretsCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return runSecretsStatus(nil, stdout)
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, secretsHelpText)
		return nil
	case "status", "list":
		return runSecretsStatus(rest, stdout)
	case "set":
		return runSecretsSet(rest, stdin, stdout, stderr)
	case "delete", "unset", "rm", "remove":
		return runSecretsDelete(rest, stdout)
	case "generate-key", "init-key":
		return runSecretsGenerateKey(rest, stdout)
	default:
		if strings.HasPrefix(sub, "-") {
			return runSecretsStatus(args, stdout)
		}
		fmt.Fprint(stderr, secretsHelpText)
		return fmt.Errorf("unknown secrets subcommand %q", sub)
	}
}

func runSecretsStatus(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("secrets status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}

	paths := config.ResolvePaths()
	avail, probeErr := secrets.ProbeKeyring()
	statuses := secrets.ListStatus(config.ConfiguredSecretKeys(paths))

	payload := secretsStatusPayload{
		Service:          secrets.ServiceName,
		KeyringAvailable: avail,
		Keys:             statuses,
	}
	if probeErr != nil {
		payload.KeyringError = probeErr.Error()
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}

	if avail {
		fmt.Fprintf(stdout, "OS keyring: available (service: %s)\n", secrets.ServiceName)
	} else {
		fmt.Fprintf(stdout, "OS keyring: unavailable (%v)\n", probeErr)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintf(stdout, "%-28s %s\n", "KEY", "SOURCE")
	fmt.Fprintf(stdout, "%-28s %s\n", strings.Repeat("-", 28), strings.Repeat("-", 8))
	for _, st := range statuses {
		fmt.Fprintf(stdout, "%-28s %s\n", st.Key, st.Source)
	}
	return nil
}

func runSecretsSet(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("secrets set", flag.ContinueOnError)
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: jobhunt secrets set <KEY>")
	}
	if fs.NArg() > 1 {
		return errors.New("do not pass secret values as CLI arguments (visible in shell history and process list); run `jobhunt secrets set <KEY>` to enter without echo, or pipe via stdin")
	}
	key := strings.TrimSpace(fs.Arg(0))
	if err := secrets.ValidateKey(key); err != nil {
		return err
	}

	val, err := readSecretInput(key, stdin, stderr)
	if err != nil {
		return err
	}
	if err := secrets.Set(key, val); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "stored %s in OS keyring (service: %s)\n", key, secrets.ServiceName)
	if envVal, ok := os.LookupEnv(key); ok && envVal != "" {
		fmt.Fprintf(stderr, "note: %s is also set in the current environment, which takes precedence over the OS keyring\n", key)
	}
	return nil
}

func readSecretInput(key string, stdin io.Reader, stderr io.Writer) (string, error) {
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprintf(stderr, "Enter value for %s: ", key)
		raw, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		if err != nil {
			return "", fmt.Errorf("read secret from terminal: %w", err)
		}
		val := strings.TrimSpace(string(raw))
		clear(raw)
		if val == "" {
			return "", fmt.Errorf("secret value for %s cannot be empty", key)
		}
		return val, nil
	}

	reader := bufio.NewReader(stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read secret from stdin: %w", err)
	}
	val := strings.TrimSpace(line)
	if val == "" {
		return "", fmt.Errorf("secret value for %s cannot be empty", key)
	}
	return val, nil
}

func runSecretsDelete(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("secrets delete", flag.ContinueOnError)
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: jobhunt secrets delete <KEY>")
	}
	key := strings.TrimSpace(fs.Arg(0))
	if err := secrets.Delete(key); err != nil {
		if errors.Is(err, secrets.ErrNotFound) {
			return fmt.Errorf("%s is not stored in OS keyring", key)
		}
		return err
	}
	fmt.Fprintf(stdout, "deleted %s from OS keyring\n", key)
	return nil
}

func runSecretsGenerateKey(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("secrets generate-key", flag.ContinueOnError)
	force := fs.Bool("force", false, "overwrite existing JOBHUNT_SECRET_KEY_BASE in OS keyring")
	if err := parseFlexibleFlags(fs, args); err != nil {
		return err
	}
	if err := secrets.GenerateAndStoreKey(*force); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "generated and stored JOBHUNT_SECRET_KEY_BASE in OS keyring (256-bit random key; value not printed)")
	return nil
}
