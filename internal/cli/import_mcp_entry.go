package cli

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

func readMCPConfigEntry(path, entry string, limit int64) (string, string, error) {
	if entry == "" || len(entry) > 128 {
		return "", "", capability.InvalidArgument("--entry requires one MCP server name")
	}
	if strings.Contains(path, "://") || strings.HasPrefix(filepath.ToSlash(path), "//") {
		return "", "", capability.InvalidArgument("--entry requires a local mcpServers file")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", capability.InvalidArgument("mcpServers source must be a regular local file")
	}
	raw, err := readBundleFile(path, limit)
	if err != nil {
		return "", "", err
	}
	document, err := mcpEntryObject(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if err != nil {
		return "", "", capability.InvalidArgument("mcpServers source must contain one JSON object with unique keys")
	}
	entries, err := mcpEntryObject(document["mcpServers"])
	if err != nil {
		return "", "", capability.InvalidArgument("mcpServers must be a JSON object with unique server names")
	}
	target, ok := entries[entry]
	if !ok {
		return "", "", capability.NewFault("MCP_ENTRY_NOT_FOUND", "selected MCP entry was not found", "Use the exact key under mcpServers.", nil)
	}
	fields, err := mcpEntryObject(target)
	if err != nil {
		return "", "", capability.InvalidArgument("selected MCP entry must be a JSON object with unique fields")
	}
	for key := range fields {
		if key != "type" && key != "url" {
			return "", "", capability.InvalidArgument("selected MCP entry may only contain type and URL; add any credentials to the resulting local config")
		}
	}
	var endpoint, transport string
	if err := json.Unmarshal(fields["url"], &endpoint); err != nil || endpoint == "" {
		return "", "", capability.InvalidArgument("selected MCP entry requires a URL")
	}
	if kind, ok := fields["type"]; ok {
		if err := json.Unmarshal(kind, &transport); err != nil || transport == "" {
			return "", "", capability.InvalidArgument("selected MCP entry type must be http or sse")
		}
	} else {
		transport = "http"
	}
	if transport != "http" && transport != "sse" {
		return "", "", capability.InvalidArgument("selected MCP entry type must be http or sse")
	}
	u, err := url.Parse(endpoint)
	if err != nil || hostutil.RemoteURL(endpoint) != nil || u.Scheme != "https" || u.Hostname() == "" || u.ForceQuery || strings.ContainsAny(endpoint, "{}") {
		return "", "", capability.InvalidArgument("selected MCP entry requires a literal HTTPS URL without credentials, query or fragment")
	}
	return endpoint, transport, nil
}

func mcpEntryObject(raw []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	first, err := d.Token()
	if err != nil || first != json.Delim('{') || !json.Valid(raw) {
		return nil, capability.InvalidArgument("invalid JSON object")
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, capability.InvalidArgument("invalid JSON object key")
		}
		if _, exists := fields[key]; exists {
			return nil, capability.InvalidArgument("duplicate JSON object key")
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, err
		}
		fields[key] = value
	}
	return fields, nil
}

func checkMCPEntryReplacement(prior capability.ProviderConfig, source, transport string) error {
	if prior.Type != "mcp" || prior.URL != source || prior.Transport != transport {
		return capability.NewFault("NAME_CONFLICT", "selected MCP entry differs from the existing provider", "Use another --name to keep the existing endpoint and credential policy.", nil)
	}
	return nil
}

func mcpEntryReceipt(name, state, out string) map[string]any {
	receipt := importReceipt(name, "mcp", 0, state, nil)
	receipt["verified"], receipt["operation_count"] = false, nil
	if out != "" {
		withExportDestination(receipt, out)
	}
	return receipt
}
