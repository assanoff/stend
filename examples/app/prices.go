package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
)

var (
	errUnknownSKU    = errors.New("unknown sku")
	errPrices        = errors.New("prices API")
	errPricesTimeout = errors.New("prices API timed out")
)

// prices is a client of the external API that knows what a product costs.
type prices struct {
	url    string
	client *http.Client
}

// lookup returns the price of sku in cents.
func (p *prices) lookup(ctx context.Context, sku string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		p.url+"/prices/"+url.PathEscape(sku), nil)
	if err != nil {
		return 0, fmt.Errorf("price of %q: %w: %w", sku, errPrices, err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return 0, priceError(sku, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return 0, fmt.Errorf("price of %q: %w", sku, errUnknownSKU)
	default:
		return 0, fmt.Errorf("price of %q: %w: status %s",
			sku, errPrices, resp.Status)
	}
	var body struct {
		Price int64 `json:"price"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return 0, priceError(sku, err)
	}
	return body.Price, nil
}

// priceError tells a slow prices API from one that is away.
func priceError(sku string, err error) error {
	kind := errPrices
	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		kind = errPricesTimeout
	}
	return fmt.Errorf("price of %q: %w: %w", sku, kind, err)
}
