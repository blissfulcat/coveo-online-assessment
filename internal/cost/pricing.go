// Package cost estimates monthly S3 storage costs from AWS's public Price List JSON.
package cost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultBaseURL is AWS's public Price List endpoint (no IAM permissions required).
const DefaultBaseURL = "https://pricing.us-east-1.amazonaws.com"

// BytesPerGiB is AWS S3's GB-Month billing unit (binary GiB, matching tier
// boundaries such as 51200 = 50 TiB and 512000 = 500 TiB).
const BytesPerGiB = 1024 * 1024 * 1024

const (
	offerS3          = "AmazonS3"
	offerDeepArchive = "AmazonS3GlacierDeepArchive"
	maxOfferBytes    = 32 << 20
	defaultTimeout   = 30 * time.Second
)

// Dimension identifies a billable S3 storage pricing dimension.
type Dimension string

// Billable S3 storage dimensions.
const (
	DimStandard          Dimension = "TimedStorage-ByteHrs"
	DimIntFA             Dimension = "TimedStorage-INT-FA-ByteHrs"
	DimIntIA             Dimension = "TimedStorage-INT-IA-ByteHrs"
	DimIntAIA            Dimension = "TimedStorage-INT-AIA-ByteHrs"
	DimIntAA             Dimension = "TimedStorage-INT-AA-ByteHrs"
	DimIntDAA            Dimension = "TimedStorage-INT-DAA-ByteHrs"
	DimStandardIA        Dimension = "TimedStorage-SIA-ByteHrs"
	DimStandardIASmall   Dimension = "TimedStorage-SIA-SmObjects"
	DimOneZoneIA         Dimension = "TimedStorage-ZIA-ByteHrs"
	DimOneZoneIASmall    Dimension = "TimedStorage-ZIA-SmObjects"
	DimReducedRedundancy Dimension = "TimedStorage-RRS-ByteHrs"
	DimGlacierIR         Dimension = "TimedStorage-GIR-ByteHrs"
	DimGlacierIRSmall    Dimension = "TimedStorage-GIR-SmObjects"
	DimGlacier           Dimension = "TimedStorage-GlacierByteHrs"
	DimGlacierStaging    Dimension = "TimedStorage-GlacierStaging"
	DimDeepArchive       Dimension = "TimedStorage-GDA-ByteHrs"
	DimDeepArchiveStg    Dimension = "TimedStorage-GDA-Staging"
	DimExpressOneZone    Dimension = "TimedStorage-XZ-ByteHrs"
)

type usageSpec struct {
	volumeTypes []string
	// allowEmptyVolume permits matching Fee/blank-volumeType SKUs such as SmObjects.
	allowEmptyVolume bool
}

var s3Specs = map[Dimension]usageSpec{
	DimStandard:          {volumeTypes: []string{"Standard"}},
	DimIntFA:             {volumeTypes: []string{"Intelligent-Tiering Frequent Access"}},
	DimIntIA:             {volumeTypes: []string{"Intelligent-Tiering Infrequent Access"}},
	DimIntAIA:            {volumeTypes: []string{"Intelligent-Tiering Archive Instant Access"}},
	DimIntAA:             {volumeTypes: []string{"IntelligentTieringArchiveAccess"}},
	DimIntDAA:            {volumeTypes: []string{"IntelligentTieringDeepArchiveAccess"}},
	DimStandardIA:        {volumeTypes: []string{"Standard - Infrequent Access"}},
	DimStandardIASmall:   {allowEmptyVolume: true},
	DimOneZoneIA:         {volumeTypes: []string{"One Zone - Infrequent Access"}},
	DimOneZoneIASmall:    {allowEmptyVolume: true},
	DimReducedRedundancy: {volumeTypes: []string{"Reduced Redundancy"}},
	DimGlacierIR:         {volumeTypes: []string{"Glacier Instant Retrieval"}},
	DimGlacierIRSmall:    {allowEmptyVolume: true},
	DimGlacier:           {volumeTypes: []string{"Amazon Glacier"}},
	DimGlacierStaging:    {volumeTypes: []string{"Amazon Glacier Staging"}},
	DimDeepArchiveStg:    {volumeTypes: []string{"Glacier Deep Archive"}},
	DimExpressOneZone:    {volumeTypes: []string{"Express One Zone"}},
}

var deepArchiveSpecs = map[Dimension]usageSpec{
	DimDeepArchive: {volumeTypes: []string{"Glacier Deep Archive"}},
}

var (
	regionRe    = regexp.MustCompile(`^[a-z0-9-]+$`)
	usageTypeRe = regexp.MustCompile(`^(?:[A-Z0-9]+-)?(TimedStorage-.+)$`)
)

// Tier is one volume pricing bracket in USD per GiB-month.
type Tier struct {
	BeginGB      float64
	EndGB        float64
	PricePerGBMo float64
}

// RegionRates holds the parsed storage pricing table for one AWS region.
type RegionRates struct {
	Region      string
	Currency    string
	PublishedAt string
	Rates       map[Dimension][]Tier
}

// RateProvider fetches pricing tables for a region.
type RateProvider interface {
	Rates(ctx context.Context, region string, needDeepArchive bool) (RegionRates, error)
}

type cacheKey struct {
	offer  string
	region string
}

type cacheEntry struct {
	done  chan struct{}
	rates RegionRates
	err   error
}

// PriceListClient fetches and caches AWS public Price List JSON within one invocation.
type PriceListClient struct {
	BaseURL    string
	HTTPClient *http.Client

	mu    sync.Mutex
	cache map[cacheKey]*cacheEntry
}

// NewPriceListClient returns a client pointing at AWS's public Price List endpoint.
func NewPriceListClient() *PriceListClient {
	return &PriceListClient{
		BaseURL:    DefaultBaseURL,
		HTTPClient: &http.Client{Timeout: defaultTimeout},
		cache:      map[cacheKey]*cacheEntry{},
	}
}

// Rates returns storage rates for region, also fetching the Glacier Deep Archive
// offer when needDeepArchive is true.
func (c *PriceListClient) Rates(ctx context.Context, region string, needDeepArchive bool) (RegionRates, error) {
	if !regionRe.MatchString(region) {
		return RegionRates{}, fmt.Errorf("invalid AWS region %q for price list lookup", region)
	}
	s3Rates, err := c.fetchOfferCached(ctx, offerS3, region, s3Specs)
	if err != nil {
		return RegionRates{}, err
	}
	out := RegionRates{
		Region:      region,
		Currency:    s3Rates.Currency,
		PublishedAt: s3Rates.PublishedAt,
		Rates:       make(map[Dimension][]Tier, len(s3Rates.Rates)+1),
	}
	for dim, tiers := range s3Rates.Rates {
		out.Rates[dim] = tiers
	}
	if needDeepArchive {
		gdaRates, err := c.fetchOfferCached(ctx, offerDeepArchive, region, deepArchiveSpecs)
		if err != nil {
			return RegionRates{}, fmt.Errorf("deep archive pricing for %s: %w", region, err)
		}
		for dim, tiers := range gdaRates.Rates {
			out.Rates[dim] = tiers
		}
		if gdaRates.PublishedAt > out.PublishedAt {
			out.PublishedAt = gdaRates.PublishedAt
		}
	}
	return out, nil
}

func (c *PriceListClient) fetchOfferCached(ctx context.Context, offer, region string, specs map[Dimension]usageSpec) (RegionRates, error) {
	key := cacheKey{offer: offer, region: region}
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[cacheKey]*cacheEntry{}
	}
	if entry, ok := c.cache[key]; ok {
		c.mu.Unlock()
		select {
		case <-entry.done:
			return entry.rates, entry.err
		case <-ctx.Done():
			return RegionRates{}, ctx.Err()
		}
	}
	entry := &cacheEntry{done: make(chan struct{})}
	c.cache[key] = entry
	c.mu.Unlock()

	rates, err := c.fetchOffer(ctx, offer, region, specs)
	entry.rates = rates
	entry.err = err
	close(entry.done)

	// Don't pin transient cancellations in the cache for other callers.
	if err != nil && errors.Is(err, context.Canceled) {
		c.mu.Lock()
		if c.cache[key] == entry {
			delete(c.cache, key)
		}
		c.mu.Unlock()
	}
	return rates, err
}

func (c *PriceListClient) fetchOffer(ctx context.Context, offer, region string, specs map[Dimension]usageSpec) (RegionRates, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	url := fmt.Sprintf("%s/offers/v1.0/aws/%s/current/%s/index.json", base, offer, region)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return RegionRates{}, fmt.Errorf("building price list request for %s/%s: %w", offer, region, err)
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: defaultTimeout}
	}
	resp, err := client.Do(req) //nolint:gosec // base URL is configured by caller and region is validated against ^[a-z0-9-]+$
	if err != nil {
		return RegionRates{}, fmt.Errorf("fetching %s price list for %s: %w", offer, region, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return RegionRates{}, fmt.Errorf("fetching %s price list for %s: HTTP %d", offer, region, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOfferBytes+1))
	if err != nil {
		return RegionRates{}, fmt.Errorf("reading %s price list for %s: %w", offer, region, err)
	}
	if len(body) > maxOfferBytes {
		return RegionRates{}, fmt.Errorf("%s price list for %s exceeds %d bytes", offer, region, maxOfferBytes)
	}
	return parseOffer(region, body, specs)
}

type offerDoc struct {
	PublicationDate string                  `json:"publicationDate"`
	Products        map[string]offerProduct `json:"products"`
	Terms           struct {
		OnDemand map[string]map[string]offerTerm `json:"OnDemand"`
	} `json:"terms"`
}

type offerProduct struct {
	SKU        string            `json:"sku"`
	Attributes map[string]string `json:"attributes"`
}

type offerTerm struct {
	PriceDimensions map[string]offerDimension `json:"priceDimensions"`
}

type offerDimension struct {
	Unit         string            `json:"unit"`
	BeginRange   string            `json:"beginRange"`
	EndRange     string            `json:"endRange"`
	PricePerUnit map[string]string `json:"pricePerUnit"`
}

func parseOffer(region string, body []byte, specs map[Dimension]usageSpec) (RegionRates, error) {
	var doc offerDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return RegionRates{}, fmt.Errorf("parsing price list for %s: %w", region, err)
	}

	rates := map[Dimension][]Tier{}
	for sku, prod := range doc.Products {
		dim, ok := matchDimension(prod.Attributes, specs)
		if !ok {
			continue
		}
		tiers, err := extractTiers(doc.Terms.OnDemand[sku])
		if err != nil {
			return RegionRates{}, fmt.Errorf("parsing %s tiers for %s: %w", dim, region, err)
		}
		if len(tiers) == 0 {
			continue
		}
		if len(rates[dim]) == 0 {
			rates[dim] = tiers
		}
	}

	// Small-object minimum-size padding is billed at the class's storage rate;
	// fall back to the base dimension when a region omits the explicit SmObjects SKU.
	fallbacks := map[Dimension]Dimension{
		DimStandardIASmall: DimStandardIA,
		DimOneZoneIASmall:  DimOneZoneIA,
		DimGlacierIRSmall:  DimGlacierIR,
	}
	for small, base := range fallbacks {
		if _, ok := rates[small]; !ok {
			if tiers, hasBase := rates[base]; hasBase {
				rates[small] = tiers
			}
		}
	}

	return RegionRates{
		Region:      region,
		Currency:    "USD",
		PublishedAt: doc.PublicationDate,
		Rates:       rates,
	}, nil
}

func matchDimension(attrs map[string]string, specs map[Dimension]usageSpec) (Dimension, bool) {
	m := usageTypeRe.FindStringSubmatch(attrs["usagetype"])
	if len(m) != 2 {
		return "", false
	}
	dim := Dimension(m[1])
	spec, ok := specs[dim]
	if !ok {
		return "", false
	}
	vol := attrs["volumeType"]
	if vol == "" {
		return dim, spec.allowEmptyVolume
	}
	if len(spec.volumeTypes) == 0 {
		return dim, spec.allowEmptyVolume
	}
	return dim, slices.Contains(spec.volumeTypes, vol)
}

func extractTiers(terms map[string]offerTerm) ([]Tier, error) {
	var tiers []Tier
	for _, term := range terms {
		for _, pd := range term.PriceDimensions {
			if pd.Unit != "GB-Mo" {
				continue
			}
			rawPrice, ok := pd.PricePerUnit["USD"]
			if !ok {
				return nil, errors.New("missing USD pricePerUnit")
			}
			price, err := strconv.ParseFloat(rawPrice, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid USD price %q: %w", rawPrice, err)
			}
			begin, err := parseRange(pd.BeginRange)
			if err != nil {
				return nil, fmt.Errorf("invalid beginRange %q: %w", pd.BeginRange, err)
			}
			end, err := parseRange(pd.EndRange)
			if err != nil {
				return nil, fmt.Errorf("invalid endRange %q: %w", pd.EndRange, err)
			}
			tiers = append(tiers, Tier{BeginGB: begin, EndGB: end, PricePerGBMo: price})
		}
	}
	sort.Slice(tiers, func(i, j int) bool { return tiers[i].BeginGB < tiers[j].BeginGB })
	return tiers, nil
}

func parseRange(s string) (float64, error) {
	if strings.EqualFold(s, "Inf") {
		return math.Inf(1), nil
	}
	return strconv.ParseFloat(s, 64)
}
