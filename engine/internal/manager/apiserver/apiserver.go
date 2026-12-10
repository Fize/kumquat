package apiserver

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"

	apirequest "k8s.io/apiserver/pkg/endpoints/request"

	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/fize/kumquat/engine/internal/manager/apiserver/handler"
	clusterregistry "github.com/fize/kumquat/engine/internal/manager/apiserver/registry/cluster"
	"github.com/fize/kumquat/engine/internal/manager/apiserver/registry/clusterpod"
	"github.com/rancher/remotedialer"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apiserver/pkg/endpoints/openapi"
	"k8s.io/apiserver/pkg/registry/rest"
	genericapiserver "k8s.io/apiserver/pkg/server"
	"k8s.io/apiserver/pkg/server/options"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/cluster/v1alpha1"
)

type APIServer struct {
	Client       client.Client
	TunnelServer *remotedialer.Server
	Port         int
	Scheme       *runtime.Scheme
	// Pods serves the clusterpods queries from Engine's member-cluster caches.
	Pods clusterpod.PodSource
	// Inspect reads pod logs and events straight from member clusters.
	Inspect clusterpod.PodInspector
}

type APIServerOptions struct {
	SecureServing  *options.SecureServingOptionsWithLoopback
	Authentication *options.DelegatingAuthenticationOptions
	Authorization  *options.DelegatingAuthorizationOptions
	Audit          *options.AuditOptions
	Features       *options.FeatureOptions
}

func NewAPIServerOptions() *APIServerOptions {
	return &APIServerOptions{
		SecureServing:  options.NewSecureServingOptions().WithLoopback(),
		Authentication: options.NewDelegatingAuthenticationOptions(),
		Authorization:  options.NewDelegatingAuthorizationOptions(),
		Audit:          options.NewAuditOptions(),
		Features:       options.NewFeatureOptions(),
	}
}

func (s *APIServer) Start(ctx context.Context) error {
	logger := ctrl.Log.WithName("apiserver")
	logger.Info("Starting APIServer with custom configuration")
	o := NewAPIServerOptions()
	o.SecureServing.BindPort = s.Port
	// The manager chart mounts the cert-manager issued tunnel certificate at
	// this path.  Use it for the aggregated API/tunnel server so remote agents
	// validate the configured external SAN.  When running outside Kubernetes
	// (or without the Secret), MaybeDefaultWithSelfSignedCerts still provides a
	// development fallback below.
	const mountedCertDir = "/tmp/k8s-webhook-server/serving-certs"
	o.SecureServing.ServerCert.CertDirectory = mountedCertDir
	o.SecureServing.ServerCert.CertKey.CertFile = mountedCertDir + "/tls.crt"
	o.SecureServing.ServerCert.CertKey.KeyFile = mountedCertDir + "/tls.key"

	codecs := serializer.NewCodecFactory(s.Scheme)

	if err := o.SecureServing.MaybeDefaultWithSelfSignedCerts("localhost", nil, []net.IP{net.ParseIP("127.0.0.1")}); err != nil {
		return fmt.Errorf("error creating self-signed certificates: %v", err)
	}

	serverConfig := genericapiserver.NewRecommendedConfig(codecs)

	// Configure OpenAPI with dummy definitions to prevent crash due to missing model definitions
	serverConfig.OpenAPIConfig = genericapiserver.DefaultOpenAPIConfig(GetOpenAPIDefinitions, openapi.NewDefinitionNamer(s.Scheme))
	serverConfig.OpenAPIConfig.Info.Title = "Kumquat"
	serverConfig.OpenAPIConfig.Info.Version = "0.1"

	// Skip installation of the endpoint itself, but we still provided the config to satisfy the builder dependencies
	serverConfig.Config.SkipOpenAPIInstallation = true

	// Provide a minimal OpenAPI V3 config (cannot be nil)
	serverConfig.OpenAPIV3Config = genericapiserver.DefaultOpenAPIV3Config(GetOpenAPIDefinitions, openapi.NewDefinitionNamer(s.Scheme))
	serverConfig.OpenAPIV3Config.Info.Title = "Kumquat"
	serverConfig.OpenAPIV3Config.Info.Version = "0.1"

	if err := o.SecureServing.ApplyTo(&serverConfig.SecureServing, &serverConfig.LoopbackClientConfig); err != nil {
		return err
	}
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		if err := o.Authentication.ApplyTo(&serverConfig.Authentication, serverConfig.SecureServing, nil); err != nil {
			return err
		}
		if err := o.Authorization.ApplyTo(&serverConfig.Authorization); err != nil {
			return err
		}
	}

	serverConfig.RequestInfoResolver = &tunnelRequestInfoResolver{delegate: genericapiserver.NewRequestInfoResolver(&serverConfig.Config)}
	serverConfig.Config.BuildHandlerChainFunc = buildHandlerChain

	completedConfig := serverConfig.Complete()

	server, err := completedConfig.New("kumquat-apiserver", genericapiserver.NewEmptyDelegate())
	if err != nil {
		return err
	}

	if err := s.installAPIResources(server, s.Scheme, codecs); err != nil {
		return err
	}

	handler.InstallHandler(server.Handler.NonGoRestfulMux, s.Client, s.TunnelServer)

	return server.PrepareRun().Run(ctx.Done())
}

func (s *APIServer) installAPIResources(server *genericapiserver.GenericAPIServer, scheme *runtime.Scheme, codecs serializer.CodecFactory) error {
	v1alpha1storage := map[string]rest.Storage{}
	v1alpha1storage["clusters"] = clusterregistry.NewREST(s.Client)
	v1alpha1storage["clusters/proxy"] = clusterregistry.NewProxyREST(s.Client, s.TunnelServer)
	if s.Pods != nil {
		v1alpha1storage["clusterpods"] = clusterpod.NewREST(s.Client, s.Pods)
	}
	if s.Inspect != nil {
		v1alpha1storage["clusterpodlogs"] = clusterpod.NewLogREST(s.Client, s.Inspect)
		v1alpha1storage["clusterpodevents"] = clusterpod.NewEventsREST(s.Client, s.Inspect)
	}

	apiGroupInfo := genericapiserver.NewDefaultAPIGroupInfo(clusterv1alpha1.GroupVersion.Group, scheme, metav1.ParameterCodec, codecs)
	apiGroupInfo.VersionedResourcesStorageMap[clusterv1alpha1.GroupVersion.Version] = v1alpha1storage
	apiGroupInfo.PrioritizedVersions = []schema.GroupVersion{clusterv1alpha1.GroupVersion}

	return server.InstallAPIGroup(&apiGroupInfo)
}

// Tunnel routes use the same named cluster proxy permission as the aggregated API.
// /connect independently authenticates the cluster-bound bootstrap token.
type tunnelRequestInfoResolver struct {
	delegate apirequest.RequestInfoResolver
}

func (r *tunnelRequestInfoResolver) NewRequestInfo(req *http.Request) (*apirequest.RequestInfo, error) {
	info, err := r.delegate.NewRequestInfo(req)
	if err != nil {
		return nil, err
	}
	name := ""
	if strings.HasPrefix(req.URL.Path, "/proxy/") {
		name = strings.SplitN(strings.TrimPrefix(req.URL.Path, "/proxy/"), "/", 2)[0]
	}
	if req.URL.Path == "/internal/check" {
		name = req.URL.Query().Get("cluster")
	}
	if strings.HasPrefix(req.URL.Path, "/proxy/") || req.URL.Path == "/internal/check" {
		info.IsResourceRequest = true
		info.APIGroup = clusterv1alpha1.GroupVersion.Group
		info.APIVersion = clusterv1alpha1.GroupVersion.Version
		info.Resource = "clusters"
		info.Subresource = "proxy"
		info.Name = name
		info.Namespace = ""
		info.Verb = map[string]string{"GET": "get", "HEAD": "get", "POST": "create", "PUT": "update", "PATCH": "patch", "DELETE": "delete"}[req.Method]
	}
	return info, nil
}
func buildHandlerChain(apiHandler http.Handler, c *genericapiserver.Config) http.Handler {
	secured := genericapiserver.DefaultBuildHandlerChain(apiHandler, c)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/connect" {
			apiHandler.ServeHTTP(w, r)
			return
		}
		// Local development without delegated authentication must fail closed.
		if (strings.HasPrefix(r.URL.Path, "/proxy/") || r.URL.Path == "/internal/check") && (c.Authentication.Authenticator == nil || c.Authorization.Authorizer == nil) {
			http.Error(w, "authentication and authorization required", http.StatusUnauthorized)
			return
		}
		secured.ServeHTTP(w, handler.WithPeerAuthorization(r))
	})
}
