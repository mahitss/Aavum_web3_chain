package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/nexus402/agent-facilitator/internal/x402"
)

const crawlTimeout = 8 * time.Second

var ErrUnregistered = errors.New("worker has no ERC-8004 passport")

type Checker interface {
	Check(ctx context.Context, wallet string) (agentID uint64, reliabilityBps uint64, err error)
}

type Accept struct {
	Scheme  string `json:"scheme"`
	Network string `json:"network"`
	Asset   string `json:"asset"`
	Amount  string `json:"amount"`
	PayTo   string `json:"payTo"`
}

type Resource struct {
	ResourceURL    string   `json:"resourceUrl"`
	Service        string   `json:"service"`
	Description    string   `json:"description"`
	Accepts        []Accept `json:"accepts"`
	ERC8004AgentID uint64   `json:"erc8004AgentId"`
	ReliabilityBps uint64   `json:"reliabilityBps"`
	LastVerifiedAt string   `json:"lastVerifiedAt"`
}

type Catalog struct {
	mu        sync.Mutex
	seeds     []string
	extra     []string
	resources []Resource
	check     Checker
	client    *http.Client
	now       func() time.Time
}

func New(workerURLs string, check Checker) *Catalog {
	return &Catalog{
		seeds:  splitURLs(workerURLs),
		check:  check,
		client: &http.Client{Timeout: crawlTimeout},
		now:    time.Now,
	}
}

func (c *Catalog) Loop(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 60 * time.Second
	}
	c.Crawl(ctx)
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.Crawl(ctx)
		}
	}
}

func (c *Catalog) Register(ctx context.Context, baseURL string) (Resource, error) {
	base, err := normalizeBase(baseURL)
	if err != nil {
		return Resource{}, err
	}
	found, err := c.verifyBase(ctx, base)
	if err != nil {
		return Resource{}, err
	}
	if len(found) == 0 {
		return Resource{}, fmt.Errorf("catalog has no priced services")
	}
	c.mu.Lock()
	c.extra = appendUnique(c.extra, base)
	c.resources = merge(c.resources, found)
	c.mu.Unlock()
	return found[0], nil
}

func (c *Catalog) Crawl(ctx context.Context) {
	c.mu.Lock()
	targets := append(append([]string{}, c.seeds...), c.extra...)
	c.mu.Unlock()
	var found []Resource
	for _, base := range targets {
		resources, err := c.verifyBase(ctx, base)
		if err != nil {
			continue
		}
		found = append(found, resources...)
	}
	c.mu.Lock()
	c.resources = found
	c.mu.Unlock()
}

func (c *Catalog) List(network, scheme, maxAmount, minBps string) []Resource {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ceiling uint64
	var hasCeiling bool
	if strings.TrimSpace(maxAmount) != "" {
		parsed, err := strconv.ParseUint(strings.TrimSpace(maxAmount), 10, 64)
		if err == nil {
			ceiling = parsed
			hasCeiling = true
		}
	}
	var floor uint64
	if strings.TrimSpace(minBps) != "" {
		parsed, err := strconv.ParseUint(strings.TrimSpace(minBps), 10, 64)
		if err == nil {
			floor = parsed
		}
	}
	out := make([]Resource, 0, len(c.resources))
	for _, resource := range c.resources {
		if resource.ReliabilityBps < floor {
			continue
		}
		accepts := make([]Accept, 0, len(resource.Accepts))
		for _, accept := range resource.Accepts {
			if network != "" && !strings.EqualFold(accept.Network, network) {
				continue
			}
			if scheme != "" && accept.Scheme != scheme {
				continue
			}
			if hasCeiling {
				amount, err := strconv.ParseUint(accept.Amount, 10, 64)
				if err != nil || amount > ceiling {
					continue
				}
			}
			accepts = append(accepts, accept)
		}
		if len(accepts) == 0 {
			continue
		}
		resource.Accepts = accepts
		out = append(out, resource)
	}
	return out
}

func (c *Catalog) verifyBase(ctx context.Context, base string) ([]Resource, error) {
	doc, err := c.fetchCatalog(ctx, base)
	if err != nil {
		return nil, err
	}
	if doc.Network != "" && doc.Network != x402.Network {
		return nil, fmt.Errorf("catalog network %s is not %s", doc.Network, x402.Network)
	}
	if !common.IsHexAddress(doc.Worker) {
		return nil, fmt.Errorf("catalog worker is not an address")
	}
	if c.check == nil {
		return nil, fmt.Errorf("passport checker is unset")
	}
	agentID, bps, err := c.check.Check(ctx, common.HexToAddress(doc.Worker).Hex())
	if err != nil {
		return nil, err
	}
	verifiedAt := c.now().UTC().Format(time.RFC3339)
	payTo := common.HexToAddress(doc.Worker).Hex()
	var resources []Resource
	for _, service := range doc.Services {
		if strings.TrimSpace(service.Name) == "" {
			continue
		}
		accepts := acceptsFor(service, doc.Schemes, payTo)
		if len(accepts) == 0 {
			continue
		}
		description := strings.TrimSpace(service.Input)
		if description == "" {
			description = service.Name
		}
		resources = append(resources, Resource{
			ResourceURL:    base + "/api/v1/compute",
			Service:        service.Name,
			Description:    description,
			Accepts:        accepts,
			ERC8004AgentID: agentID,
			ReliabilityBps: bps,
			LastVerifiedAt: verifiedAt,
		})
	}
	sort.Slice(resources, func(i, j int) bool { return resources[i].Service < resources[j].Service })
	return resources, nil
}

func (c *Catalog) fetchCatalog(ctx context.Context, base string) (catalogDocument, error) {
	var doc catalogDocument
	reqCtx, cancel := context.WithTimeout(ctx, crawlTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/.well-known/nexus402.json", nil)
	if err != nil {
		return doc, err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return doc, fmt.Errorf("catalog is unreachable")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return doc, fmt.Errorf("catalog returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return doc, err
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return doc, fmt.Errorf("catalog is not valid JSON")
	}
	if len(doc.Services) == 0 || strings.TrimSpace(doc.Worker) == "" {
		return doc, fmt.Errorf("catalog is missing worker services")
	}
	return doc, nil
}

type catalogDocument struct {
	Worker   string           `json:"worker"`
	Network  string           `json:"network"`
	Schemes  []string         `json:"schemes"`
	Services []catalogService `json:"services"`
}

type catalogService struct {
	Name       string   `json:"name"`
	PriceUnits string   `json:"priceUnits"`
	Schemes    []string `json:"schemes"`
	UptoUnits  string   `json:"uptoUnits"`
	Input      string   `json:"input"`
}

func acceptsFor(service catalogService, catalogSchemes []string, payTo string) []Accept {
	schemes := service.Schemes
	if len(schemes) == 0 {
		schemes = catalogSchemes
	}
	if len(schemes) == 0 {
		schemes = []string{"exact"}
	}
	var accepts []Accept
	seen := map[string]bool{}
	for _, scheme := range schemes {
		scheme = strings.TrimSpace(scheme)
		if scheme == "" || seen[scheme] {
			continue
		}
		seen[scheme] = true
		amount := service.PriceUnits
		if scheme == "upto" && service.UptoUnits != "" {
			amount = service.UptoUnits
		}
		if amount == "" {
			continue
		}
		accepts = append(accepts, Accept{
			Scheme:  scheme,
			Network: x402.Network,
			Asset:   x402.TUSD8,
			Amount:  amount,
			PayTo:   payTo,
		})
	}
	return accepts
}

func splitURLs(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		base, err := normalizeBase(part)
		if err != nil {
			continue
		}
		out = appendUnique(out, base)
	}
	return out
}

func normalizeBase(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", fmt.Errorf("base URL is empty")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("base URL must be http or https")
	}
	return trimmed, nil
}

func appendUnique(urls []string, base string) []string {
	for _, existing := range urls {
		if existing == base {
			return urls
		}
	}
	return append(urls, base)
}

func merge(current, extra []Resource) []Resource {
	out := append([]Resource{}, current...)
	for _, resource := range extra {
		replaced := false
		for index := range out {
			if out[index].ResourceURL == resource.ResourceURL && out[index].Service == resource.Service {
				out[index] = resource
				replaced = true
			}
		}
		if !replaced {
			out = append(out, resource)
		}
	}
	return out
}
