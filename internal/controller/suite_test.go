package controller

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	evalsv1alpha1 "github.com/kungergely92/eval-operator/api/v1alpha1"
)

// These tests run against a real kube-apiserver and etcd started by envtest.
// No controllers run there: there's no Job controller, no garbage collector,
// no scheduler. Tests call Reconcile directly. To simulate a finished shard,
// set the Job's status conditions yourself.

var (
	k8sClient  client.Client
	testScheme = runtime.NewScheme()
)

// needEnvtest skips a test that needs the API server when envtest isn't set
// up. Plain unit tests in this package still run.
func needEnvtest(t *testing.T) {
	t.Helper()
	if k8sClient == nil {
		t.Skip("KUBEBUILDER_ASSETS is not set (run `make test` in eval-operator/)")
	}
}

func TestMain(m *testing.M) {
	utilruntime.Must(clientgoscheme.AddToScheme(testScheme))
	utilruntime.Must(evalsv1alpha1.AddToScheme(testScheme))

	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		// Keeps `go test ./...` from the repository root usable. Run
		// `make test` in eval-operator/ to run the envtest tests for real.
		fmt.Println("skipping envtest tests: KUBEBUILDER_ASSETS is not set (run `make test` in eval-operator/)")
		os.Exit(m.Run())
	}

	testEnv := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}

	cfg, err := testEnv.Start()
	if err != nil {
		fmt.Fprintf(os.Stderr, "starting envtest: %v\n", err)
		os.Exit(1)
	}

	k8sClient, err = client.New(cfg, client.Options{Scheme: testScheme})
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating client: %v\n", err)
		_ = testEnv.Stop()
		os.Exit(1)
	}

	code := m.Run()

	if err := testEnv.Stop(); err != nil {
		fmt.Fprintf(os.Stderr, "stopping envtest: %v\n", err)
	}
	os.Exit(code)
}
