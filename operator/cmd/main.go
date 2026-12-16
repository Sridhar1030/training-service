/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"context"
	"flag"
	"os"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	configv1 "github.com/openshift/api/config/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	platformcache "github.com/opendatahub-io/odh-platform-utilities/pkg/cache"
	platformlabels "github.com/opendatahub-io/odh-platform-utilities/pkg/metadata/labels"

	componentsv1alpha1 "github.com/opendatahub-io/training-service/operator/api/v1alpha1"
	componentsv1beta1 "github.com/opendatahub-io/training-service/operator/api/v1beta1"
	"github.com/opendatahub-io/training-service/operator/internal/controller"
	operatortls "github.com/opendatahub-io/training-service/operator/internal/tls"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	// +kubebuilder:scaffold:imports
)

const trainingServicePartOf = "training-service"

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(apiextensionsv1.AddToScheme(scheme))

	utilruntime.Must(componentsv1beta1.AddToScheme(scheme))
	utilruntime.Must(componentsv1alpha1.AddToScheme(scheme))
	utilruntime.Must(gatewayv1.Install(scheme))
	utilruntime.Must(configv1.Install(scheme))
	// +kubebuilder:scaffold:scheme
}

func main() {
	var metricsAddr string
	var metricsCertPath string
	var probeAddr string
	var secureMetrics bool
	var chartPath string
	var configMapName string
	var operatorNamespace string
	flag.StringVar(&chartPath, "operand-chart-path", "/opt/charts/training-service",
		"Path to the packaged operand Helm chart.")
	flag.StringVar(&configMapName, "module-configmap", "training-service-operator-config",
		"Module configuration ConfigMap name.")
	flag.StringVar(&operatorNamespace, "operator-namespace", os.Getenv("POD_NAMESPACE"),
		"Namespace containing module configuration.")
	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8443",
		"The address the metrics endpoint binds to. Use :8443 for HTTPS or :8080 for HTTP.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"Serve metrics via HTTPS with authn/authz. Use --metrics-secure=false for HTTP.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"Directory containing the metrics server TLS cert and key.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	opts := zap.Options{
		Development: true,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	restCfg := ctrl.GetConfigOrDie()
	bootstrapClient, err := client.New(restCfg, client.Options{Scheme: scheme})
	if err != nil {
		setupLog.Error(err, "unable to create bootstrap client")
		os.Exit(1)
	}
	tlsResult, err := operatortls.Resolve(context.Background(), bootstrapClient, setupLog)
	if err != nil {
		setupLog.Error(err, "unable to resolve cluster TLS profile")
		os.Exit(1)
	}

	// Scope the cache to the applications namespace to avoid watching
	// resources cluster-wide. Injected by the ODH platform operator.
	// When unset (standalone/dev), nil falls back to all namespaces.
	var cacheNamespaces map[string]cache.Config
	if appNS := os.Getenv("APPLICATIONS_NAMESPACE"); appNS != "" {
		cacheNamespaces = map[string]cache.Config{appNS: {}}
		if operatorNamespace != "" {
			cacheNamespaces[operatorNamespace] = cache.Config{}
		}
		setupLog.Info("scoping cache to applications namespace", "namespace", appNS)
	}

	metricsOpts := operatortls.MetricsServerOptions(metricsAddr, secureMetrics, metricsCertPath, tlsResult.TLSOpts)
	mgr, err := ctrl.NewManager(restCfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsOpts,
		WebhookServer:          webhook.NewServer(operatortls.WebhookServerOptions(tlsResult.TLSOpts)),
		HealthProbeBindAddress: probeAddr,
		// Cache hardening: label selectors ensure only training-service
		// managed resources are cached.
		Cache: cache.Options{
			DefaultTransform:  platformcache.StripUnusedFields(),
			DefaultNamespaces: cacheNamespaces,
			ByObject: map[client.Object]cache.ByObject{
				&appsv1.Deployment{}: {
					Label: labels.SelectorFromSet(labels.Set{platformlabels.PlatformPartOf: trainingServicePartOf}),
				},
				&corev1.Service{}: {
					Label: labels.SelectorFromSet(labels.Set{platformlabels.PlatformPartOf: trainingServicePartOf}),
				},
			},
		},
		// Disable cache for Namespace to prevent an implicit cluster-wide
		// informer from namespace ensure calls.
		Client: client.Options{
			Cache: &client.CacheOptions{
				DisableFor: []client.Object{
					&corev1.Namespace{},
				},
			},
		},
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	ctx, cancel := context.WithCancel(ctrl.SetupSignalHandler())
	defer cancel()

	if err := (&controller.TrainingServiceReconciler{
		Client:                mgr.GetClient(),
		APIReader:             mgr.GetAPIReader(),
		Scheme:                mgr.GetScheme(),
		KubeConfig:            restCfg,
		ChartPath:             chartPath,
		ConfigMapName:         configMapName,
		OperatorNamespace:     operatorNamespace,
		ApplicationsNamespace: os.Getenv("APPLICATIONS_NAMESPACE"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "TrainingService")
		os.Exit(1)
	}
	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	if err := operatortls.SetupWatcher(mgr, tlsResult, cancel, setupLog); err != nil {
		setupLog.Error(err, "unable to set up TLS profile watcher")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctx); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
