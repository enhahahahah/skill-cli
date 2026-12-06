package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
	"github.com/wolvever/skill-cli/internal/hostutil"
)

const streamStartupTimeout = 30 * time.Second

type streamFlags struct {
	enabled bool
	format  string
	idle    time.Duration
}

func addStreamFlags(c *cobra.Command) *streamFlags {
	f := &streamFlags{}
	c.Flags().BoolVarP(&f.enabled, "no-buffer", "N", false, "Write HTTP response bytes as they arrive; streaming has no default total timeout")
	c.Flags().StringVar(&f.format, "stream-format", "raw", "With -N, write raw bytes or SSE events as ndjson")
	c.Flags().DurationVar(&f.idle, "idle-timeout", 0, "With -N, maximum gap between SSE payloads (default 90s for SSE); byte idle timeout for other media")
	return f
}

func streamEnabled(c *cobra.Command) bool {
	if c == nil || c.Name() != "call" {
		return false
	}
	enabled, _ := c.Flags().GetBool("no-buffer")
	return enabled
}

func validateStreamOutput(c *cobra.Command) error {
	for _, name := range []string{"output", "output-file", "select", "store-result", "max-output-bytes", "overwrite", "pretty", "result-ttl", "result-quota"} {
		if c.Flags().Changed(name) {
			return capability.InvalidArgument("--" + name + " cannot combine with -N; use shell redirection to save stream output")
		}
	}
	return nil
}

func printStreamError(c *cobra.Command, data any, err error) error {
	if err == nil {
		return nil
	}
	var done *printedError
	if errors.As(err, &done) {
		return err
	}
	var fault *capability.Fault
	if !errors.As(err, &fault) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		err = capability.InvalidArgument(err.Error())
	}
	_, _ = fmt.Fprintln(c.ErrOrStderr(), string(capability.Encode(data, err)))
	return &printedError{error: err}
}

type streamInvocation struct {
	ctx      context.Context
	cancel   context.CancelFunc
	start    time.Time
	deadline time.Time
	id       string
	options  capability.StreamOptions
}

func (f *streamFlags) begin(c *cobra.Command, o *options) (*streamInvocation, error) {
	if !f.enabled {
		if c.Flags().Changed("stream-format") || c.Flags().Changed("idle-timeout") {
			return nil, capability.InvalidArgument("stream-format and idle-timeout require -N")
		}
		return nil, nil
	}
	if o.gateway != "" || o.catalogURL != "" {
		return nil, capability.InvalidArgument("-N requires native HTTP execution without --gateway or --catalog")
	}
	for _, name := range []string{"dry-run", "expect-contract", "paginate", "max-pages", "max-items", "invocation-id", "approval-credential"} {
		if c.Flags().Changed(name) {
			return nil, capability.InvalidArgument("--" + name + " cannot combine with -N")
		}
	}
	if f.format != "raw" && f.format != "ndjson" {
		return nil, capability.InvalidArgument("stream-format must be raw or ndjson")
	}
	if c.Flags().Changed("idle-timeout") && f.idle <= 0 {
		return nil, capability.InvalidArgument("idle-timeout must be positive")
	}
	started := time.Now()
	id := hostutil.NewRequestID()
	parent := hostutil.WithRequestID(c.Context(), id)
	var ctx context.Context
	var cancel context.CancelFunc
	if c.Flags().Changed("timeout") {
		ctx, cancel = context.WithDeadline(parent, started.Add(o.timeout))
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	return &streamInvocation{
		ctx: ctx, cancel: cancel, start: started, deadline: started.Add(streamStartupTimeout), id: id,
		options: capability.StreamOptions{Writer: c.OutOrStdout(), NDJSON: f.format == "ndjson", IdleTimeout: f.idle},
	}, nil
}

func streamStartupFault() error {
	return capability.NewFault("STREAM_STARTUP_TIMEOUT", "timed out before receiving stream headers", "Check the provider, specification source, and network before retrying.", nil)
}

func (s *streamInvocation) startupContext() (context.Context, context.CancelFunc) {
	return context.WithDeadline(s.ctx, s.deadline)
}

func (s *streamInvocation) startupError(err error) error {
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	if time.Until(s.deadline) <= 0 {
		return streamStartupFault()
	}
	return err
}

func (s *streamInvocation) ready() error {
	s.options.StartupTimeout = time.Until(s.deadline)
	return s.startupError(nil)
}

func runOperationStream(c *cobra.Command, o *options, stream *streamInvocation, target string, args map[string]any, flags *operationUploadFlags) error {
	ctx, cancel := stream.startupContext()
	defer cancel()
	cfg, err := loadSelectedConfig(ctx, o)
	if err != nil {
		return printStreamError(c, configurationSelectionCandidates(o, err), stream.startupError(err))
	}
	provider, op, qualified := strings.Cut(target, ".")
	if !qualified || provider == "" || op == "" {
		return capability.InvalidArgument("OpenAPI streaming requires call provider.operation")
	}
	if _, ok := cfg.Providers[provider]; !ok {
		data, err := missingTarget(configurationRecords(cfg), target, false, candidateScope(o)...)
		return printStreamError(c, data, err)
	}
	var upload *capability.UploadOptions
	if flags.active(c) {
		if c.Flags().Changed("content-type") && strings.TrimSpace(flags.media) == "" {
			return capability.InvalidArgument("content-type must be a declared media type")
		}
		if err := validateTransferMode(c, o); err != nil {
			return err
		}
		options, sources, err := flags.open(o.transfer.maxBytes)
		defer func() {
			for _, src := range sources {
				_ = src.file.Close()
			}
		}()
		if err != nil {
			return err
		}
		upload = &options
		stream.options.CheckUpload = func() error {
			for _, src := range sources {
				if err := src.check(); err != nil {
					return err
				}
			}
			return nil
		}
	}
	r := newRuntime(cfg, o)
	defer r.Close()
	if err := stream.ready(); err != nil {
		return err
	}
	data, err := r.StreamOperation(stream.ctx, target, args, upload, stream.options)
	if errors.Is(err, capability.ErrOperationNotFound) {
		caps, _ := listOperationCandidates(ctx, r, provider)
		candidates, lookupErr := missingConfiguredOperation(o, cfg, provider, target, caps)
		return printStreamError(c, candidates, lookupErr)
	}
	return printStreamError(c, data, err)
}
