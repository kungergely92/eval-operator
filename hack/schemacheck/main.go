// Command schemacheck sends hand-written objects to a real API server (started
// by envtest, with this project's CRDs installed) and prints what the server
// did with each one: the stored object with defaults filled in, or the
// validation errors.
//
// Objects are sent as plain maps (unstructured), exactly as written in the
// file, so zeros and empty strings reach the server. Typed Go objects would
// drop them through omitempty.
//
// An object whose kind and name already appeared earlier in the file is sent
// as an update of the stored one, so immutability rules can be checked too.
//
// Run it through scripts/check-schema.sh.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: schemacheck <crd-dir> <objects.yaml>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(crdDir, file string) error {
	objs, err := readObjects(file)
	if err != nil {
		return err
	}

	env := &envtest.Environment{CRDDirectoryPaths: []string{crdDir}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	if err != nil {
		return fmt.Errorf("starting envtest: %w", err)
	}
	defer func() { _ = env.Stop() }()

	c, err := client.New(cfg, client.Options{})
	if err != nil {
		return err
	}

	ctx := context.Background()
	rejected := 0
	for i, obj := range objs {
		if obj.GetNamespace() == "" {
			obj.SetNamespace("default")
		}
		fmt.Printf("--- #%d %s/%s\n", i+1, obj.GetKind(), obj.GetName())

		action := "create"
		existing := &unstructured.Unstructured{}
		existing.SetGroupVersionKind(obj.GroupVersionKind())
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), existing); err == nil {
			action = "update"
			obj.SetResourceVersion(existing.GetResourceVersion())
			err = c.Update(ctx, obj)
			report(action, obj, err, &rejected)
			continue
		}
		report(action, obj, c.Create(ctx, obj), &rejected)
	}
	fmt.Printf("\n%d object(s), %d rejected\n", len(objs), rejected)
	return nil
}

func report(action string, obj *unstructured.Unstructured, err error, rejected *int) {
	if err != nil {
		*rejected++
		var status apierrors.APIStatus
		if errors.As(err, &status) && status.Status().Details != nil {
			fmt.Printf("REJECTED (%s):\n", action)
			for _, cause := range status.Status().Details.Causes {
				fmt.Printf("  %s: %s\n", cause.Field, cause.Message)
			}
			return
		}
		fmt.Printf("REJECTED (%s): %v\n", action, err)
		return
	}
	// Show only the spec: that's where the defaults land, and metadata is noise.
	spec, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec")
	out, _ := yaml.Marshal(map[string]any{"spec": spec})
	fmt.Printf("ACCEPTED (%s), stored as:\n%s", action, indent(string(out)))
}

func readObjects(file string) ([]*unstructured.Unstructured, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	var objs []*unstructured.Unstructured
	for {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			if errors.Is(err, io.EOF) {
				return objs, nil
			}
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if len(m) == 0 {
			continue // empty document, e.g. a leading ---
		}
		objs = append(objs, &unstructured.Unstructured{Object: m})
	}
}

func indent(s string) string {
	return "  " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n  ") + "\n"
}
