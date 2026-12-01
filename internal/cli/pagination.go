package cli

import (
	"github.com/spf13/cobra"
	"github.com/wolvever/skill-cli/internal/capability"
)

type paginationFlags struct {
	enabled      bool
	pages, items int
}

func addPaginationFlags(cmd *cobra.Command) *paginationFlags {
	p := &paginationFlags{}
	cmd.Flags().BoolVar(&p.enabled, "paginate", false, "Explicit GET-only pagination using an operator-configured mapping")
	cmd.Flags().IntVar(&p.pages, "max-pages", 10, "Pagination page budget,1..100; requires paginate")
	cmd.Flags().IntVar(&p.items, "max-items", 1000, "Pagination item budget,1..100000; requires paginate")
	return p
}
func (p *paginationFlags) apply(c *cobra.Command, request capability.Request) (capability.Request, error) {
	if !p.enabled && (c.Flags().Changed("max-pages") || c.Flags().Changed("max-items")) {
		return request, capability.InvalidArgument("max-pages/max-items require paginate")
	}
	request.Paginate = p.enabled
	if p.enabled {
		if p.pages < 1 || p.pages > 100 || p.items < 1 || p.items > 100000 {
			return request, capability.InvalidArgument("pagination limits: max-pages1..100 and max-items1..100000")
		}
		request.Pagination = capability.PaginationLimits{MaxPages: p.pages, MaxItems: p.items}
	}
	return request, nil
}
func executePagination(c *cobra.Command, o *options, p *paginationFlags, request capability.Request) error {
	req, err := p.apply(c, request)
	if err != nil {
		return err
	}
	return execute(c, o, req)
}
