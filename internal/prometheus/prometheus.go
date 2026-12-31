// Package prometheus asks the cluster's Prometheus. Isotope has none of its own.
package prometheus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Client asks one server.
type Client struct {
	address string
	http    *http.Client
}

// New returns a client of the server at an address such as http://prometheus.monitoring.svc:9090.
func New(address string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("the address of Prometheus has to be like http://prometheus.monitoring.svc:9090, and is %q", address)
	}
	return &Client{strings.TrimSuffix(address, "/"), &http.Client{Timeout: 20 * time.Second}}, nil
}

// Point is a value at a time.
type Point struct {
	At    time.Time
	Value float64
}

// Line is one series.
type Line struct {
	Labels map[string]string
	Points []Point
}

// Range is a query over time.
func (c *Client) Range(ctx context.Context, query string, from, to time.Time, step time.Duration) ([]Line, error) {
	return c.ask(ctx, "/api/v1/query_range", url.Values{"query": {query}, "start": {seconds(from)}, "end": {seconds(to)}, "step": {strconv.FormatFloat(step.Seconds(), 'f', -1, 64)}})
}

// Now is a query for the present values, a point each.
func (c *Client) Now(ctx context.Context, query string) ([]Line, error) {
	return c.ask(ctx, "/api/v1/query", url.Values{"query": {query}})
}

func seconds(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', 3, 64)
}

type point Point

func (p *point) UnmarshalJSON(b []byte) error {
	var at float64
	var value string
	if err := json.Unmarshal(b, &[]any{&at, &value}); err != nil {
		return err
	}
	v, err := strconv.ParseFloat(value, 64)
	p.At, p.Value = time.UnixMilli(int64(at*1000)).UTC(), v
	return err
}

func (c *Client) ask(ctx context.Context, path string, form url.Values) ([]Line, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	var answer struct {
		Status, Error string
		Data          struct {
			Result []struct {
				Metric map[string]string
				Value  *point
				Values []point
			}
		}
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 32<<20)).Decode(&answer); err != nil {
		return nil, fmt.Errorf("prometheus answered %s, and not as it does", response.Status)
	}
	if answer.Status != "success" {
		return nil, errors.New("prometheus refused the query: " + answer.Error)
	}
	lines := make([]Line, 0, len(answer.Data.Result))
	for _, r := range answer.Data.Result {
		if r.Value != nil {
			r.Values = append(r.Values, *r.Value)
		}
		line := Line{Labels: r.Metric, Points: make([]Point, 0, len(r.Values))}
		for _, p := range r.Values {
			if !math.IsNaN(p.Value) && !math.IsInf(p.Value, 0) { // JSON has neither.
				line.Points = append(line.Points, Point(p))
			}
		}
		if len(line.Points) > 0 {
			lines = append(lines, line)
		}
	}
	return lines, nil
}
