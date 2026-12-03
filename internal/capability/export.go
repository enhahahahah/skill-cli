package capability

import "context"

// ExportCatalog obtains complete capability contracts without invoking business operations.
func (r *Runtime) ExportCatalog(ctx context.Context, name string) ([]Capability, error) {
	p, err := r.provider(ctx, name)
	if err != nil {
		return nil, err
	}
	raw, release, err := providerLease(p)
	if err != nil {
		return nil, err
	}
	defer release()
	caps, err := raw.Discover(ctx)
	if err != nil {
		return nil, err
	}
	if d, ok := raw.(interface {
		Describe(context.Context, string) (Capability, error)
	}); ok {
		for i := range caps {
			cap, err := d.Describe(ctx, caps[i].ID)
			if err != nil {
				return nil, err
			}
			caps[i] = cap
		}
	}
	filtered := []Capability{}
	for _, cap := range caps {
		if permitted(r.config.Providers[name], cap.ID) {
			filtered = append(filtered, cap)
		}
	}
	return filtered, nil
}

func (r *Runtime) ServerName(ctx context.Context, name string) string {
	p, err := r.provider(ctx, name)
	if err != nil {
		return ""
	}
	raw, release, err := providerLease(p)
	if err != nil {
		return ""
	}
	defer release()
	if m, ok := raw.(*mcpProvider); ok {
		if v := m.session.InitializeResult(); v != nil && v.ServerInfo != nil {
			return v.ServerInfo.Name
		}
	}
	return ""
}
