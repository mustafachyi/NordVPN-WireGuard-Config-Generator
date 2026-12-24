package client

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"nordgen/internal/constants"
	"nordgen/internal/models"
	"nordgen/internal/textutil"
	"nordgen/internal/wireguard"
)

const (
	credentialsResponseLimit = 64 * 1024
	geoResponseLimit         = 64 * 1024
	serversResponseLimit     = 64 * 1024 * 1024
	readTimeout              = 15 * time.Second
	userAgent                = "nordgen/1"
)

var ErrUnauthorized = errors.New("unauthorized")

type unauthorizedStatus int

func (status unauthorizedStatus) Error() string { return fmt.Sprintf("HTTP %d", int(status)) }
func (unauthorizedStatus) Unwrap() error        { return ErrUnauthorized }

type endpoints struct {
	servers string
	geo     string
	creds   string
}

type NordClient struct {
	httpClient *http.Client
	endpoints  endpoints
}

func NewNordClient() *NordClient {
	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		MaxConnsPerHost:       10,
		MaxIdleConns:          10,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: readTimeout,
	}
	return newNordClient(&http.Client{
		Timeout:   25 * time.Second,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, endpoints{
		servers: constants.ServersURL,
		geo:     constants.GeoURL,
		creds:   constants.CredsURL,
	})
}

func newNordClient(httpClient *http.Client, target endpoints) *NordClient {
	return &NordClient{
		httpClient: httpClient,
		endpoints:  target,
	}
}

func (c *NordClient) CloseIdleConnections() {
	c.httpClient.CloseIdleConnections()
}

func (c *NordClient) GetKey(ctx context.Context, token string) (string, error) {
	var value string
	var object, found bool
	err := c.getJSON(ctx, c.endpoints.creds, &token, credentialsResponseLimit, func(d *responseDecoder) {
		object = d.object(func(name string) {
			if name == "nordlynx_private_key" {
				value, found = d.text()
			} else {
				d.skip()
			}
		})
	})
	if errors.Is(err, ErrUnauthorized) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("get credentials: %w", err)
	}
	if !object {
		return "", errors.New("credentials response was not a JSON object")
	}
	if !found {
		return "", errors.New("credentials response did not contain a private key")
	}
	privateKey := textutil.TrimSpace(value)
	if err := wireguard.ValidateKey(privateKey); err != nil {
		return "", fmt.Errorf("credentials response contained an invalid private key: %w", err)
	}
	return privateKey, nil
}

func (c *NordClient) GetGeo(ctx context.Context) (models.Coordinates, error) {
	var coords models.Coordinates
	var object, lat, lon bool
	err := c.getJSON(ctx, c.endpoints.geo, nil, geoResponseLimit, func(d *responseDecoder) {
		object = d.object(func(name string) {
			switch name {
			case "latitude":
				coords.Latitude, lat = d.number()
			case "longitude":
				coords.Longitude, lon = d.number()
			default:
				d.skip()
			}
		})
	})
	if err != nil {
		return models.Coordinates{}, fmt.Errorf("get geolocation: %w", err)
	}
	if !object {
		return models.Coordinates{}, errors.New("geolocation response was not a JSON object")
	}
	if !lat || !lon || coords.Latitude < -90 || coords.Latitude > 90 || coords.Longitude < -180 || coords.Longitude > 180 {
		return models.Coordinates{}, errors.New("geolocation response contained invalid coordinates")
	}
	return coords, nil
}

func (c *NordClient) GetServers(ctx context.Context) ([]models.RawServer, error) {
	var servers []models.RawServer
	var array, nonempty bool
	err := c.getJSON(ctx, c.endpoints.servers, nil, serversResponseLimit, func(d *responseDecoder) {
		array = d.array(func() {
			nonempty = true
			if server := d.server(); len(server.Locations) != 0 {
				servers = append(servers, server)
			}
		})
	})
	if err != nil {
		return nil, fmt.Errorf("get servers: %w", err)
	}
	if !array {
		return nil, errors.New("server response was not a JSON array")
	}
	if !nonempty {
		return nil, errors.New("server response was empty")
	}
	if len(servers) == 0 {
		return []models.RawServer{{}}, nil
	}
	return servers, nil
}

type responseReader struct {
	io.LimitedReader
	timer *time.Timer
}

func (r *responseReader) Read(p []byte) (int, error) {
	n, err := r.LimitedReader.Read(p)
	if n > 0 {
		r.timer.Reset(readTimeout)
	}
	return n, err
}

func (c *NordClient) getJSON(ctx context.Context, target string, token *string, limit int64, decode func(*responseDecoder)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if token != nil {
		req.SetBasicAuth("token", *token)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("perform request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return unauthorizedStatus(resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	if resp.ContentLength > limit {
		return fmt.Errorf("response exceeded %d bytes", limit)
	}
	body := &responseReader{
		LimitedReader: io.LimitedReader{R: resp.Body, N: limit + 1},
		timer:         time.AfterFunc(readTimeout, func() { cancel(context.DeadlineExceeded) }),
	}
	defer body.timer.Stop()
	d := newResponseDecoder(body)
	decode(d)
	if d.err == nil {
		_, err = d.decoder.ReadToken()
	}
	if cause := context.Cause(ctx); cause != nil {
		return fmt.Errorf("perform request: %w", cause)
	}
	if body.N == 0 {
		return fmt.Errorf("response exceeded %d bytes", limit)
	}
	if d.err != nil {
		if errors.Is(d.err, io.EOF) && body.N == limit+1 {
			return errors.New("response body was empty")
		}
		return responseError("decode response", d.err)
	}
	if err == nil {
		return errors.New("decode response: multiple JSON values")
	}
	if !errors.Is(err, io.EOF) {
		return responseError("decode trailing response data", err)
	}
	return nil
}

func responseError(operation string, err error) error {
	if syntax, ok := errors.AsType[*jsontext.SyntacticError](err); ok {
		return fmt.Errorf("%s: invalid JSON at byte %d", operation, syntax.ByteOffset)
	}
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return fmt.Errorf("perform request: %w", err)
}
