package bootstrap

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	"aquaflux.ctfcup.kube/services/aquaflux/internal/kube"
)

func readRBACManifests(dir string) ([]kube.Manifest, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var objects []kube.Manifest

	// ReadDir sorts names, so namespace manifests precede namespaced resources.
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if entry.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}

		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}

		reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))

		for document := 1; ; document++ {
			data, err := reader.Read()
			if errors.Is(err, io.EOF) {
				break
			}

			if err != nil {
				return nil, fmt.Errorf("read %s document %d: %w", entry.Name(), document, err)
			}

			var obj kube.Manifest
			if err := yaml.UnmarshalStrict(data, &obj); err != nil {
				return nil, fmt.Errorf("decode %s document %d: %w", entry.Name(), document, err)
			}

			if len(obj) != 0 {
				objects = append(objects, obj)
			}
		}
	}

	if len(objects) == 0 {
		return nil, errors.New("expected nonempty RBAC manifests")
	}

	return objects, nil
}
