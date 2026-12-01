package capability

import (
	"context"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/wolvever/skill-cli/internal/credentials"
)

// Templates are data, never shell expressions. Substituted values are not
// recursively expanded, and diagnostics never include the template or value.
func walkBinding(value string, resolve func(string, string, bool) (string, error)) (string, error) {
	var out strings.Builder
	for {
		i := strings.Index(value, "${")
		if i < 0 {
			out.WriteString(value)
			break
		}
		out.WriteString(value[:i])
		value = value[i+2:]
		end := strings.IndexByte(value, '}')
		if end < 0 {
			return "", bindingSyntaxError()
		}
		expr := value[:end]
		value = value[end+1:]
		name, fallback, hasDefault := strings.Cut(expr, ":-")
		if strings.HasPrefix(name, "keyring:") {
			if hasDefault || !credentials.ValidName(strings.TrimPrefix(name, "keyring:")) {
				return "", bindingSyntaxError()
			}
		} else if !credentials.ValidEnv(name) {
			return "", bindingSyntaxError()
		}
		if strings.Contains(fallback, "${") {
			return "", bindingSyntaxError()
		}
		v, err := resolve(name, fallback, hasDefault)
		if err != nil {
			return "", err
		}
		out.WriteString(v)
		if out.Len() > credentials.MaxSecretBytes {
			return "", bindingSyntaxError()
		}
	}
	if out.Len() > credentials.MaxSecretBytes {
		return "", bindingSyntaxError()
	}
	return out.String(), nil
}

func bindingSyntaxError() error {
	return NewFault("CONFIG_ERROR", "invalid header or environment template", "Use literal text, ${ENV_NAME}, ${ENV_NAME:-default}, or ${keyring:name}; values must fit within 64 KiB.", nil)
}

func validBindingValue(value string, header bool) bool {
	if len(value) > credentials.MaxSecretBytes || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r == 0 || (header && (r < 32 || r == 127)) {
			return false
		}
	}
	return true
}

func validateBinding(value string, header bool) error {
	if !validBindingValue(value, header) {
		return bindingSyntaxError()
	}
	_, err := walkBinding(value, func(string, string, bool) (string, error) { return "", nil })
	return err
}

func headersUseEnvironment(headers map[string]string) bool {
	for _, value := range headers {
		if strings.Contains(value, "${") {
			return true
		}
	}
	return false
}

func expandBinding(ctx context.Context, c ProviderConfig, value string, header bool) (string, error) {
	if err := validateBinding(value, header); err != nil {
		return "", err
	}
	if c.CatalogSource != "" && strings.Contains(value, "${") {
		return "", NewFault("CONFIG_ERROR", "remote catalog cannot read host secrets", "Bind credentials in a trusted local provider configuration.", nil)
	}
	result, err := walkBinding(value, func(name, fallback string, hasDefault bool) (string, error) {
		if strings.HasPrefix(name, "keyring:") {
			alias := strings.TrimPrefix(name, "keyring:")
			if c.resolver == nil {
				return "", NewFault("CONFIG_ERROR", "credential resolver is unavailable", "Use the configured runtime.", nil)
			}
			r := credentials.New(map[string]credentials.Definition{alias: {Source: "keyring"}}, c.resolver.StoreBackend())
			v, err := r.Resolve(ctx, alias)
			return v, CredentialFault(err)
		}
		v, ok := os.LookupEnv(name)
		if !ok || v == "" {
			if hasDefault {
				return fallback, nil
			}
			return "", NewFault("AUTH_FAILED", "required environment variable is unset or empty: "+name, "Set the variable in the trusted host environment or configure an explicit default.", nil)
		}
		return v, nil
	})
	if err != nil {
		return "", err
	}
	if !validBindingValue(result, header) {
		return "", NewFault("AUTH_FAILED", "resolved header or environment value is invalid", "Headers must be single-line text; environment values cannot contain NUL. Values must fit within 64 KiB.", nil)
	}
	return result, nil
}
