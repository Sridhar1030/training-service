package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	components "github.com/opendatahub-io/training-service/operator/api/v1beta1"
)

const (
	valueEnabled         = "enabled"
	defaultNamespace     = "opendatahub"
	defaultConfigMapName = "training-service-operator-config"
	defaultChartPath     = "/opt/charts/training-service"
	operandName          = "training-service"
	fieldManager         = "training-service-operator"
	partOfLabel          = "platform.opendatahub.io/part-of"
	ownerUIDLabel        = "training.opendatahub.io/owner-uid"
)

type operandConfig struct {
	namespace        string
	gateway          bool
	gatewayName      string
	gatewayNamespace string
	hostname         string
	pathPrefix       string
	distribution     components.Distribution
	data             map[string]string
}

var gatewayConfigGVK = schema.GroupVersionKind{
	Group: "services.platform.opendatahub.io", Version: "v1alpha1", Kind: "GatewayConfig",
}

func (r *TrainingServiceReconciler) reader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

func (r *TrainingServiceReconciler) configKey() types.NamespacedName {
	ns := r.OperatorNamespace
	if ns == "" {
		ns = defaultNamespace
	}
	name := r.ConfigMapName
	if name == "" {
		name = defaultConfigMapName
	}
	return types.NamespacedName{Namespace: ns, Name: name}
}

func (r *TrainingServiceReconciler) loadConfig(ctx context.Context, ts *components.TrainingService) (*operandConfig, error) {
	var cm corev1.ConfigMap
	if err := r.reader().Get(ctx, r.configKey(), &cm); err != nil {
		return nil, fmt.Errorf("reading module configuration %s: %w", r.configKey(), err)
	}
	data := cm.Data
	value := func(key, fallback string) string {
		if v := strings.TrimSpace(data[key]); v != "" {
			return v
		}
		return fallback
	}
	ns := ts.Spec.AppNamespace
	if ns == "" {
		ns = r.ApplicationsNamespace
	}
	if ns == "" {
		ns = defaultNamespace
	}
	if errs := validation.IsDNS1123Label(ns); len(errs) != 0 {
		return nil, fmt.Errorf("invalid applications namespace: %s", strings.Join(errs, "; "))
	}
	if r.ApplicationsNamespace != "" && ns != r.ApplicationsNamespace {
		return nil, fmt.Errorf("appNamespace must match platform APPLICATIONS_NAMESPACE %q", r.ApplicationsNamespace)
	}
	cfg := &operandConfig{
		namespace:        ns,
		gateway:          ts.Spec.Exposure != components.ExposureCluster,
		gatewayName:      value("gateway.name", "data-science-gateway"),
		gatewayNamespace: value("gateway.namespace", "openshift-ingress"),
		hostname:         value("gateway.domain", ""),
		pathPrefix:       value("gateway.pathPrefix", "/training"),
		distribution:     components.Distribution{Name: value("distribution.name", "Standalone"), Version: value("distribution.version", "0.1.0")},
		data:             data,
	}
	if ts.Spec.Exposure != "" && ts.Spec.Exposure != components.ExposureGateway && ts.Spec.Exposure != components.ExposureCluster {
		return nil, fmt.Errorf("unsupported exposure %q; use Gateway or Cluster", ts.Spec.Exposure)
	}
	if cfg.gateway {
		if errs := validation.IsDNS1123Subdomain(cfg.gatewayName); len(errs) != 0 {
			return nil, fmt.Errorf("invalid gateway.name")
		}
		if errs := validation.IsDNS1123Label(cfg.gatewayNamespace); len(errs) != 0 {
			return nil, fmt.Errorf("invalid gateway.namespace")
		}
		if !strings.HasPrefix(cfg.pathPrefix, "/") || cfg.pathPrefix == "/" || strings.ContainsAny(cfg.pathPrefix, "?#%\\") || strings.Contains(cfg.pathPrefix, "..") || strings.Contains(cfg.pathPrefix, "//") || strings.HasSuffix(cfg.pathPrefix, "/") {
			return nil, fmt.Errorf("gateway.pathPrefix must be an absolute non-root path without a trailing slash, traversal or URL escapes")
		}
		if cfg.hostname == "" {
			gateway := &unstructured.Unstructured{}
			gateway.SetGroupVersionKind(gatewayConfigGVK)
			if err := r.reader().Get(ctx, types.NamespacedName{Name: "default-gateway"}, gateway); err != nil {
				return nil, fmt.Errorf("shared Gateway configuration is unavailable: %w", err)
			}
			cfg.hostname, _, _ = unstructured.NestedString(gateway.Object, "status", "domain")
			if cfg.hostname == "" {
				return nil, fmt.Errorf("shared Gateway has not published its domain")
			}
		}
		if errs := validation.IsDNS1123Subdomain(cfg.hostname); len(errs) != 0 {
			return nil, fmt.Errorf("invalid gateway.domain")
		}
	}
	return cfg, nil
}

func (cfg *operandConfig) values(ts *components.TrainingService) (map[string]interface{}, error) {
	image := strings.TrimSpace(os.Getenv("RELATED_IMAGE_ODH_TRAINING_SERVICE_IMAGE"))
	if image == "" {
		image = cfg.data["service.image"]
	}
	runtimeImage := strings.TrimSpace(os.Getenv("RELATED_IMAGE_ODH_TRAINING_RUNTIME_IMAGE"))
	if runtimeImage == "" {
		runtimeImage = cfg.data["trainingRuntime.image"]
	}
	values := map[string]interface{}{
		"fullnameOverride": operandName,
		"route":            map[string]interface{}{valueEnabled: false},
		"gateway":          map[string]interface{}{valueEnabled: cfg.gateway, "name": cfg.gatewayName, "namespace": cfg.gatewayNamespace, "hostname": cfg.hostname, "pathPrefix": cfg.pathPrefix},
		"networkPolicy":    map[string]interface{}{valueEnabled: true},
		"podLabels":        map[string]interface{}{partOfLabel: operandName, ownerUIDLabel: string(ts.UID)},
		"mlflow":           map[string]interface{}{"grantTrainingAccess": false, "server": map[string]interface{}{"create": false}},
		"resources": map[string]interface{}{
			"requests": map[string]interface{}{"cpu": "100m", "memory": "256Mi"},
			"limits":   map[string]interface{}{"cpu": "1", "memory": "1Gi"},
		},
	}
	if image != "" {
		values["image"] = map[string]interface{}{"reference": image}
	}
	if runtimeImage != "" {
		values["trainingRuntime"] = map[string]interface{}{"image": runtimeImage}
	}
	for _, service := range ts.Spec.Service {
		if service.Name != operandName {
			return nil, fmt.Errorf("unsupported service resource override %q; expected %s", service.Name, operandName)
		}
		raw, err := json.Marshal(service.Resources)
		if err != nil {
			return nil, fmt.Errorf("encoding service resources: %w", err)
		}
		var resources map[string]interface{}
		if err := json.Unmarshal(raw, &resources); err != nil {
			return nil, fmt.Errorf("decoding service resources: %w", err)
		}
		defaults := values["resources"].(map[string]interface{})
		for _, section := range []string{"requests", "limits"} {
			if overrides, ok := resources[section].(map[string]interface{}); ok {
				for key, value := range overrides {
					defaults[section].(map[string]interface{})[key] = value
				}
			}
		}
	}
	if raw := cfg.data["networkPolicy.ingressFrom"]; raw != "" {
		var peers []networkingv1.NetworkPolicyPeer
		decoder := json.NewDecoder(bytes.NewBufferString(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&peers); err != nil {
			return nil, fmt.Errorf("invalid networkPolicy.ingressFrom: %w", err)
		}
		for _, peer := range peers {
			if peer.IPBlock != nil || peer.PodSelector == nil {
				return nil, fmt.Errorf("networkPolicy.ingressFrom requires explicit caller pod selectors and does not support CIDRs")
			}
			for _, selector := range []*metav1.LabelSelector{peer.PodSelector, peer.NamespaceSelector} {
				if selector == nil {
					continue // Omitted namespaceSelector restricts the peer to this namespace.
				}
				if len(selector.MatchLabels) == 0 && len(selector.MatchExpressions) == 0 {
					return nil, fmt.Errorf("networkPolicy.ingressFrom selectors must select explicit labels")
				}
				if _, err := metav1.LabelSelectorAsSelector(selector); err != nil {
					return nil, fmt.Errorf("invalid networkPolicy.ingressFrom selector: %w", err)
				}
			}
		}
		// Helm requires JSON-compatible maps, not typed Kubernetes structs.
		encoded, err := json.Marshal(peers)
		if err != nil {
			return nil, err
		}
		var chartPeers []interface{}
		if err := json.Unmarshal(encoded, &chartPeers); err != nil {
			return nil, err
		}
		values["networkPolicy"].(map[string]interface{})["ingressFrom"] = chartPeers
	}
	return values, nil
}

func (cfg *operandConfig) endpoint() string {
	if cfg.gateway {
		return "https://" + cfg.hostname + cfg.pathPrefix
	}
	return fmt.Sprintf("http://%s.%s.svc:8080", operandName, cfg.namespace)
}

func isMissing(err error) bool {
	return apierrors.IsNotFound(err) || apierrors.IsGone(err) || meta.IsNoMatchError(err)
}
