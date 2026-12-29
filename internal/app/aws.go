package app

import (
	"context"

	"github.com/blissfulcat/coveo-online-assessment/internal/awsclient"
	"github.com/blissfulcat/coveo-online-assessment/internal/config"
	"github.com/blissfulcat/coveo-online-assessment/internal/cost"
	"github.com/blissfulcat/coveo-online-assessment/internal/discovery"
	"github.com/blissfulcat/coveo-online-assessment/internal/inventory"
	"github.com/blissfulcat/coveo-online-assessment/internal/live"
	"github.com/blissfulcat/coveo-online-assessment/internal/metrics"
)

// NewAWSDeps wires real AWS clients for the given options.
func NewAWSDeps(ctx context.Context, o config.Options, appVersion string) (Deps, error) {
	f, err := awsclient.New(ctx, o.Profile, "", appVersion)
	if err != nil {
		return Deps{}, err
	}
	return Deps{
		Discoverer: discovery.Discoverer{
			Client:        f.S3(f.DefaultRegion()),
			ClientFor:     func(region string) discovery.S3API { return f.S3(region) },
			DefaultRegion: f.DefaultRegion(),
			Concurrency:   o.Concurrency,
		},
		Metrics: metrics.Collector{
			ClientFor:   func(region string) metrics.CloudWatchAPI { return f.CloudWatch(region) },
			Concurrency: o.Concurrency,
			Classes:     o.StorageClasses,
		},
		Inventory: inventory.Reader{
			ClientFor:     func(region string) inventory.S3API { return f.S3(region) },
			DefaultRegion: f.DefaultRegion(),
			Concurrency:   o.Concurrency,
		},
		Live: live.Scanner{
			ClientFor:   func(region string) live.S3API { return f.S3(region) },
			Concurrency: o.Concurrency,
		},
		Cost: cost.Estimator{
			Provider:    cost.NewPriceListClient(),
			Concurrency: o.Concurrency,
			Filtered:    o.BucketPattern != "" || o.Prefix != "" || len(o.StorageClasses) > 0 || len(o.Regions) > 0,
		},
	}, nil
}
