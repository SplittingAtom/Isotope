package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/objectstore"
)

// catalogName is the one catalog databases are served from.
const catalogName = "default"

// policyName is the one parameter policy that applies.
const policyName = "default"

// PresetPostgres holds the Postgres settings of a compute size.
type PresetPostgres struct {
	SharedBuffers      string `json:"sharedBuffers" example:"512Mi"`
	EffectiveCacheSize string `json:"effectiveCacheSize" example:"1536Mi"`
	WorkMem            string `json:"workMem" example:"8Mi"`
	MaintenanceWorkMem string `json:"maintenanceWorkMem" example:"128Mi"`
	MaxConnections     int32  `json:"maxConnections" minimum:"10"`
}

// PresetSize is what a compute size gives an instance.
type PresetSize struct {
	CPU      string         `json:"cpu" example:"1"`
	Memory   string         `json:"memory" example:"2Gi"`
	Postgres PresetPostgres `json:"postgres"`
}

// Preset is a compute size.
type Preset struct {
	Name string `json:"name"`
	PresetSize
}

// CatalogExtension is an extension on offer.
type CatalogExtension struct {
	Name           string            `json:"name" minLength:"1" maxLength:"63"`
	Image          string            `json:"image,omitempty" doc:"Image that carries it. Left out, it is built into Postgres."`
	PreloadLibrary string            `json:"preloadLibrary,omitempty" doc:"Library the server loads at start, when it needs one."`
	Requires       []string          `json:"requires,omitempty" doc:"Extensions that have to be enabled with it."`
	Settings       map[string]string `json:"settings,omitempty" doc:"Settings of Postgres that it needs."`
	LibraryPaths   []string          `json:"libraryPaths,omitempty" doc:"Folders in the image with system libraries that it needs."`
	Environment    map[string]string `json:"environment,omitempty" doc:"Environment variables that it needs. ${image_root} stands for where the image is."`
}

// CatalogVersion is a major version at its published minor.
type CatalogVersion struct {
	Major      string             `json:"major" enum:"18,19"`
	Version    string             `json:"version" example:"18.7"`
	Image      string             `json:"image" minLength:"1"`
	Extensions []CatalogExtension `json:"extensions,omitempty"`
}

// Parameter is a setting of Postgres that users may change, and what it takes.
type Parameter struct {
	Name            string   `json:"name" minLength:"1" maxLength:"63" example:"statement_timeout"`
	Type            string   `json:"type" enum:"boolean,integer,real,enum,duration,size"`
	Min             string   `json:"min,omitempty" example:"0" doc:"Left out, Postgres' own limit applies."`
	Max             string   `json:"max,omitempty" example:"1d" doc:"Left out, Postgres' own limit applies."`
	Values          []string `json:"values,omitempty" doc:"The choices of an enum."`
	RestartRequired bool     `json:"restartRequired,omitempty" doc:"Whether a change restarts the database."`
}

// Catalog is what databases can be made of.
type Catalog struct {
	Versions []CatalogVersion `json:"versions" nullable:"false"`
}

// ObjectStore is a registered store, without its keys, which nobody can read.
type ObjectStore struct {
	Name        string     `json:"name"`
	EndpointURL string     `json:"endpointURL,omitempty" doc:"Left out, it is AWS S3."`
	Bucket      string     `json:"bucket"`
	Prefix      string     `json:"prefix,omitempty"`
	Region      string     `json:"region,omitempty"`
	TestedAt    *time.Time `json:"testedAt,omitempty" doc:"When it last worked."`
	Status      Status     `json:"status"`
}

// StoreKeys give access to a store.
type StoreKeys struct {
	AccessKeyID     string `json:"accessKeyId" minLength:"1"`
	SecretAccessKey string `json:"secretAccessKey" minLength:"1" writeOnly:"true"`
}

// NewObjectStore registers one.
type NewObjectStore struct {
	Name        string    `json:"name" minLength:"1" maxLength:"63" pattern:"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" patternDescription:"lowercase letters, digits and dashes"`
	EndpointURL string    `json:"endpointURL,omitempty" example:"https://s3.example.com" doc:"Left out, it is AWS S3."`
	Bucket      string    `json:"bucket" minLength:"3" maxLength:"63"`
	Prefix      string    `json:"prefix,omitempty"`
	Region      string    `json:"region,omitempty"`
	Keys        StoreKeys `json:"keys"`
}

// Named names anything else.
type Named struct {
	Name string `path:"name"`
}

func (p PresetSize) spec() (v1alpha1.ComputePresetSpec, error) {
	out := v1alpha1.ComputePresetSpec{Postgres: v1alpha1.PostgresPreset{MaxConnections: p.Postgres.MaxConnections}}
	for _, f := range []struct {
		field, value string
		to           *resource.Quantity
	}{
		{"cpu", p.CPU, &out.CPU},
		{"memory", p.Memory, &out.Memory},
		{"postgres.sharedBuffers", p.Postgres.SharedBuffers, &out.Postgres.SharedBuffers},
		{"postgres.effectiveCacheSize", p.Postgres.EffectiveCacheSize, &out.Postgres.EffectiveCacheSize},
		{"postgres.workMem", p.Postgres.WorkMem, &out.Postgres.WorkMem},
		{"postgres.maintenanceWorkMem", p.Postgres.MaintenanceWorkMem, &out.Postgres.MaintenanceWorkMem},
	} {
		q, err := amount(f.field, f.value)
		if err != nil {
			return out, err
		}
		if q == nil {
			return out, badField(f.field, "%s is needed", f.field)
		}
		*f.to = *q
	}
	return out, nil
}

func storeOf(o *v1alpha1.ObjectStore) ObjectStore {
	return ObjectStore{Name: o.Name, EndpointURL: o.Spec.EndpointURL, Bucket: o.Spec.Bucket, Prefix: o.Spec.Prefix, Region: o.Spec.Region, TestedAt: timeOf(o.Status.TestedAt), Status: statusOf(o, o.Status.Status)}
}

func (s *server) platform(api huma.API) {
	add(api, s, "platform", "list-presets", http.MethodGet, "/presets", "The compute sizes on offer", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[list[Preset]], error) {
			var all v1alpha1.ComputePresetList
			if err := s.Client.List(ctx, &all); err != nil {
				return nil, err
			}
			var out []Preset
			for _, p := range all.Items {
				g := p.Spec.Postgres
				out = append(out, Preset{p.Name, PresetSize{p.Spec.CPU.String(), p.Spec.Memory.String(),
					PresetPostgres{g.SharedBuffers.String(), g.EffectiveCacheSize.String(), g.WorkMem.String(), g.MaintenanceWorkMem.String(), g.MaxConnections}}})
			}
			return listed(out), nil
		})
	add(api, s, "platform", "put-preset", http.MethodPut, "/presets/{name}", "Add or change a compute size, as a platform administrator. Databases of that size restart", http.StatusOK,
		func(ctx context.Context, in *struct {
			Named
			Body PresetSize
		}) (*body[Preset], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			spec, err := in.Body.spec()
			if err != nil {
				return nil, err
			}
			p := &v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: in.Name}}
			if err := s.put(ctx, p, func() { p.Spec = spec }); err != nil {
				return nil, err
			}
			return &body[Preset]{Preset{in.Name, in.Body}}, nil
		})
	add(api, s, "platform", "delete-preset", http.MethodDelete, "/presets/{name}", "Remove a compute size that no database uses, as a platform administrator", http.StatusNoContent,
		func(ctx context.Context, in *Named) (*nothing, error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			return nil, s.Client.Delete(ctx, &v1alpha1.ComputePreset{ObjectMeta: metav1.ObjectMeta{Name: in.Name}})
		})
	add(api, s, "platform", "get-catalog", http.MethodGet, "/catalog", "The Postgres versions and extensions on offer", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[Catalog], error) {
			var c v1alpha1.PostgresCatalog
			if err := s.Client.Get(ctx, client.ObjectKey{Name: catalogName}, &c); client.IgnoreNotFound(err) != nil {
				return nil, err
			}
			out := Catalog{Versions: []CatalogVersion{}}
			for _, v := range c.Spec.Versions {
				version := CatalogVersion{Major: v.Major, Version: v.Version, Image: v.Image}
				for _, e := range v.Extensions {
					version.Extensions = append(version.Extensions, CatalogExtension(e))
				}
				out.Versions = append(out.Versions, version)
			}
			return &body[Catalog]{out}, nil
		})
	add(api, s, "platform", "put-catalog", http.MethodPut, "/catalog", "Publish the Postgres versions and extensions on offer, as a platform administrator", http.StatusOK,
		func(ctx context.Context, in *struct{ Body Catalog }) (*body[Catalog], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			var versions []v1alpha1.PostgresVersion
			for _, v := range in.Body.Versions {
				version := v1alpha1.PostgresVersion{Major: v.Major, Version: v.Version, Image: v.Image}
				for _, e := range v.Extensions {
					version.Extensions = append(version.Extensions, v1alpha1.CatalogExtension(e))
				}
				versions = append(versions, version)
			}
			c := &v1alpha1.PostgresCatalog{ObjectMeta: metav1.ObjectMeta{Name: catalogName}}
			if err := s.put(ctx, c, func() { c.Spec.Versions = versions }); err != nil {
				return nil, err
			}
			return &body[Catalog]{in.Body}, nil
		})

	add(api, s, "platform", "list-parameters", http.MethodGet, "/parameters", "The settings of Postgres that can be changed on a database, and what each takes", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[list[Parameter]], error) {
			var p v1alpha1.ParameterPolicy
			if err := s.Client.Get(ctx, client.ObjectKey{Name: policyName}, &p); client.IgnoreNotFound(err) != nil {
				return nil, err
			}
			var out []Parameter
			for _, r := range p.Spec.Parameters {
				out = append(out, Parameter(r))
			}
			return listed(out), nil
		})
	add(api, s, "platform", "put-parameters", http.MethodPut, "/parameters", "Replace the list of settings that can be changed, as a platform administrator. Databases keep what they have", http.StatusOK,
		func(ctx context.Context, in *struct {
			Body struct {
				Items []Parameter `json:"items" nullable:"false" maxItems:"400"`
			}
		}) (*body[list[Parameter]], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			var rules []v1alpha1.ParameterRule
			for _, r := range in.Body.Items {
				rules = append(rules, v1alpha1.ParameterRule(r))
			}
			p := &v1alpha1.ParameterPolicy{ObjectMeta: metav1.ObjectMeta{Name: policyName}}
			if err := s.put(ctx, p, func() { p.Spec.Parameters = rules }); err != nil {
				return nil, err
			}
			return listed(in.Body.Items), nil
		})

	add(api, s, "platform", "list-object-stores", http.MethodGet, "/object-stores", "The object stores for backups, as a platform administrator", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[list[ObjectStore]], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			var all v1alpha1.ObjectStoreList
			if err := s.Client.List(ctx, &all); err != nil {
				return nil, err
			}
			var out []ObjectStore
			for i := range all.Items {
				out = append(out, storeOf(&all.Items[i]))
			}
			return listed(out), nil
		})
	add(api, s, "platform", "create-object-store", http.MethodPost, "/object-stores", "Test an object store and register it, as a platform administrator", http.StatusCreated,
		func(ctx context.Context, in *struct{ Body NewObjectStore }) (*body[ObjectStore], error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			b := in.Body
			note(ctx, func(e *history.Entry) { e.Target, e.Detail = b.Name, "bucket "+b.Bucket })
			store, err := objectstore.Register(ctx, s.Client, s.OpenStore, s.Namespace, b.Name, v1alpha1.ObjectStoreSpec{EndpointURL: b.EndpointURL, Bucket: b.Bucket, Prefix: b.Prefix, Region: b.Region},
				objectstore.Keys(b.Keys))
			if err != nil {
				return nil, s.storeError(err)
			}
			return &body[ObjectStore]{storeOf(store)}, nil
		})
	add(api, s, "platform", "replace-object-store-keys", http.MethodPut, "/object-stores/{name}/keys", "Test new keys for an object store and use them, as a platform administrator", http.StatusNoContent,
		func(ctx context.Context, in *struct {
			Named
			Body StoreKeys
		}) (*nothing, error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			var store v1alpha1.ObjectStore
			if err := s.Client.Get(ctx, client.ObjectKey{Name: in.Name}, &store); err != nil {
				return nil, err
			}
			return nil, s.storeError(objectstore.ReplaceKeys(ctx, s.Client, s.OpenStore, s.Namespace, &store, objectstore.Keys(in.Body)))
		})
	add(api, s, "platform", "delete-object-store", http.MethodDelete, "/object-stores/{name}", "Forget an object store that no project uses, as a platform administrator. What is in it stays", http.StatusNoContent,
		func(ctx context.Context, in *Named) (*nothing, error) {
			if err := s.administer(ctx); err != nil {
				return nil, err
			}
			return nil, s.Client.Delete(ctx, &v1alpha1.ObjectStore{ObjectMeta: metav1.ObjectMeta{Name: in.Name}})
		})
}

// storeError makes a failed connection test an answer. Its words hold no key.
func (s *server) storeError(err error) error {
	if failed := new(objectstore.TestError); errors.As(err, &failed) {
		return refuse(http.StatusUnprocessableEntity, "%s", failed.Error())
	}
	return err
}

// put creates or changes a thing with a fixed name.
func (s *server) put(ctx context.Context, object client.Object, change func()) error {
	err := s.Client.Get(ctx, client.ObjectKeyFromObject(object), object)
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	change()
	if err != nil {
		return s.Client.Create(ctx, object)
	}
	return s.Client.Update(ctx, object)
}
