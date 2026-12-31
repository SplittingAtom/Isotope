// Package kubetest starts a real Kubernetes API server for tests, with Isotope's resources
// installed. It runs no controllers and no pods.
package kubetest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// Cluster is an API server that lasts as long as the test.
type Cluster struct {
	// Client may do anything.
	Client client.Client
	// Webhooks says where the API server expects the admission check, with its certificate.
	Webhooks    envtest.WebhookInstallOptions
	environment *envtest.Environment
}

// Start returns a typed client for a new API server that lasts as long as the test.
func Start(t *testing.T) client.Client {
	t.Helper()
	return start(t, envtest.WebhookInstallOptions{}).Client
}

// StartCluster starts an API server for a test that also runs the controller.
func StartCluster(t *testing.T) *Cluster {
	t.Helper()
	return start(t, envtest.WebhookInstallOptions{})
}

// StartWithAdmission starts one that asks the admission check about every write. Until a test
// serves it, those writes fail.
func StartWithAdmission(t *testing.T) *Cluster {
	t.Helper()
	return start(t, envtest.WebhookInstallOptions{Paths: []string{path("config/webhook")}})
}

func path(inRepository string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "../..", inRepository)
}

// operatorDefinitions is where the CloudNativePG module in use keeps its resource definitions.
func operatorDefinitions(t *testing.T) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Dir}}", "github.com/cloudnative-pg/cloudnative-pg").Output()
	if err != nil {
		t.Fatalf("finding CloudNativePG's resource definitions: %v", err)
	}
	return filepath.Join(strings.TrimSpace(string(out)), "config/crd/bases")
}

// start fails, and does not skip, when the server's binaries are missing.
func start(t *testing.T, webhooks envtest.WebhookInstallOptions) *Cluster {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Fatal("KUBEBUILDER_ASSETS is not set; run the tests with: make test-go")
	}
	environment := &envtest.Environment{
		CRDDirectoryPaths:     []string{path("config/crd"), path("internal/kubetest/testdata"), operatorDefinitions(t)},
		ErrorIfCRDPathMissing: true,
		WebhookInstallOptions: webhooks,
	}
	config, err := environment.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := environment.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := kruntime.NewScheme()
	for _, add := range []func(*kruntime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	return &Cluster{Client: c, Webhooks: environment.WebhookInstallOptions, environment: environment}
}

// AsController returns access with the controller's permissions in config/rbac and no others.
func (c *Cluster) AsController(t *testing.T) *rest.Config {
	t.Helper()
	return c.as(t, "isotope-controller", "config/rbac/role.yaml")
}

// AsAPI returns access with the API server's permissions and no others.
func (c *Cluster) AsAPI(t *testing.T) *rest.Config {
	t.Helper()
	return c.as(t, "isotope-api", "config/rbac/api.yaml")
}

func (c *Cluster) as(t *testing.T, user, roles string) *rest.Config {
	t.Helper()
	manifest, err := os.ReadFile(path(roles))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Client.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "isotope-system"}}); client.IgnoreAlreadyExists(err) != nil {
		t.Fatal(err)
	}
	var objects []client.Object
	subjects := []rbacv1.Subject{{Kind: "User", Name: user, APIGroup: rbacv1.GroupName}}
	for _, document := range strings.Split(string(manifest), "\n---\n") {
		var kind metav1.TypeMeta
		if err := yaml.Unmarshal([]byte(document), &kind); err != nil {
			t.Fatal(err)
		}
		switch kind.Kind {
		case "ClusterRole":
			role := &rbacv1.ClusterRole{}
			if err := yaml.UnmarshalStrict([]byte(document), role); err != nil {
				t.Fatal(err)
			}
			objects = append(objects, role, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: role.Name}, Subjects: subjects,
				RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kind.Kind, Name: role.Name}})
		case "Role":
			role := &rbacv1.Role{}
			if err := yaml.UnmarshalStrict([]byte(document), role); err != nil {
				t.Fatal(err)
			}
			objects = append(objects, role, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: role.Name, Namespace: role.Namespace}, Subjects: subjects,
				RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kind.Kind, Name: role.Name}})
		default:
			t.Fatalf("config/rbac holds a %q, which this helper does not know", kind.Kind)
		}
	}
	for _, object := range objects {
		if err := c.Client.Create(t.Context(), object); err != nil {
			t.Fatal(err)
		}
	}
	added, err := c.environment.AddUser(envtest.User{Name: user}, nil)
	if err != nil {
		t.Fatal(err)
	}
	config := added.Config()
	config.QPS = -1 // As the programs have it. The default is five requests a second.
	return config
}
