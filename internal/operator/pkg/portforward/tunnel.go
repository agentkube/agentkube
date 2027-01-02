package portforward

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/agentkube/operator/pkg/cache"
	"github.com/agentkube/operator/pkg/kubeconfig"
	"github.com/agentkube/operator/pkg/logger"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
)

const (
	// startTimeout is how long a forward has to open before it is given up.
	startTimeout = 30 * time.Second
	// podCheckInterval is how often the pod behind a forward is looked at.
	podCheckInterval = 5 * time.Second
)

// startPortForward opens a port forward and returns once it accepts
// connections, or with the reason it could not be opened.
func startPortForward(kContext *kubeconfig.Context, cache cache.Cache[interface{}],
	p portForwardRequest, token string,
) error {
	clientset, err := kContext.ClientSetWithToken(token)
	if err != nil {
		return fmt.Errorf("failed to create portforward request: %v", err)
	}

	// Room for one signal, so asking a forward to stop never has to wait.
	stopChan, readyChan := make(chan struct{}, 1), make(chan struct{})

	forwarder, err := newForwarder(kContext, p, token, stopChan, readyChan)
	if err != nil {
		return err
	}

	ended := make(chan error, 1)
	go func() { ended <- forwarder.ForwardPorts() }() // Returns when the forward ends.

	select {
	case <-readyChan:
	case err := <-ended:
		return fmt.Errorf("could not start the port forward: %v", err)
	case <-time.After(startTimeout):
		askToStop(stopChan)

		return fmt.Errorf("could not start the port forward: no answer after %s", startTimeout)
	}

	forward := portForward{
		ID:               p.ID,
		closeChan:        stopChan,
		Pod:              p.Pod,
		Cluster:          p.Cluster,
		Namespace:        p.Namespace,
		Service:          p.Service,
		ServiceNamespace: p.ServiceNamespace,
		TargetPort:       p.TargetPort,
		Status:           RUNNING,
		Port:             p.Port,
	}
	portforwardStore(cache, forward)

	go watchForward(cache, forward, ended, podCheckInterval, func() error {
		return checkIfPodIsRunning(clientset, p.Namespace, p.Pod)
	})

	return nil
}

func newForwarder(kContext *kubeconfig.Context, p portForwardRequest, token string,
	stopChan, readyChan chan struct{},
) (*portforward.PortForwarder, error) {
	rConf, err := kContext.RESTConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to create portforward request: %v", err)
	}

	if token != "" {
		rConf.BearerToken = token
	}

	roundTripper, upgrader, err := spdy.RoundTripperFor(rConf)
	if err != nil {
		return nil, fmt.Errorf("failed to create portforward request: %v", err)
	}

	requestURL := fmt.Sprintf("%s/api/v1/namespaces/%s/pods/%s/portforward", rConf.Host, p.Namespace, p.Pod)

	reqURL, err := url.Parse(requestURL)
	if err != nil {
		return nil, fmt.Errorf("portforward request: failed to parse url: %v", err)
	}

	dialer := spdy.NewDialer(upgrader, &http.Client{Transport: roundTripper}, http.MethodPost, reqURL)

	forwarder, err := portforward.New(dialer, []string{p.Port + ":" + p.TargetPort},
		stopChan, readyChan, io.Discard, io.Discard)
	if err != nil {
		return nil, fmt.Errorf("portforward request: failed to create portforward: %v", err)
	}

	return forwarder, nil
}

// askToStop tells a forward to close. It is safe to call more than once, and
// for a forward that has already ended.
func askToStop(stopChan chan struct{}) {
	select {
	case stopChan <- struct{}{}:
	default:
	}
}

// watchForward follows a forward until it ends and records how it went. It
// closes the forward if its pod goes away. One failed check is not enough for
// that: the network may be down for a moment.
func watchForward(cache cache.Cache[interface{}], forward portForward,
	ended <-chan error, interval time.Duration, checkPod func() error,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case err := <-ended:
			recordEnd(cache, forward, err)

			return
		case <-ticker.C:
			err := checkPod()
			if err == nil || !podIsGone(err) {
				continue
			}

			logger.Log(logger.LevelError, map[string]string{"pod": forward.Pod}, err, "closing portforward")
			askToStop(forward.closeChan)
			<-ended
			recordEnd(cache, forward, err)

			return
		}
	}
}

var errPodNotRunning = errors.New("pod is not running")

func podIsGone(err error) bool {
	return errors.Is(err, errPodNotRunning) || apierrors.IsNotFound(err)
}

func checkIfPodIsRunning(clientset *kubernetes.Clientset, namespace string, pod string) error {
	ctx, cancel := context.WithTimeout(context.Background(), podCheckInterval)
	defer cancel()

	p, err := clientset.CoreV1().Pods(namespace).Get(ctx, pod, v1.GetOptions{})
	if err != nil {
		return err
	}

	if p.Status.Phase != corev1.PodRunning {
		return errPodNotRunning
	}

	return nil
}
