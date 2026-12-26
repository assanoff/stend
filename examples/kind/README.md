# kind: the tests against a Kubernetes cluster

A cluster of [kind](https://kind.sigs.k8s.io) on this machine, with the application, its database
and stend as plain manifests, tested by the suites of [../running-env](../running-env/). stend
deploys nothing here: `kubectl` does. It needs `kind`, `kubectl` and
[hurl](https://hurl.dev/docs/installation.html), and the ports 18080 and 18081 free.

```sh
export KUBECONFIG=$PWD/kubeconfig   # the cluster stays out of your ~/.kube/config
docker build -t example-app:dev ../app
docker build -t example-stend:dev ../..
kind create cluster --config cluster.yaml
kind load docker-image --name stend-example example-app:dev example-stend:dev
kubectl create configmap stend-mocks --from-file=../running-env/mocks
kubectl apply -f stand.yaml
kubectl wait --for=condition=available deployment --all --timeout=300s
curl -sf --retry 60 --retry-delay 1 --retry-all-errors --fail-early \
  http://localhost:18080/health http://localhost:18081/api/health > /dev/null
stend -C ../running-env suite --url http://localhost:18081
```

`curl` waits for the ports: Kubernetes routes them to the pods a moment after the pods are
available, and until then resets the connections.

Hurl runs on this machine here. The same suites run inside the cluster too, where nothing but
`kubectl` is needed, with the addresses of `cluster.env` in `stand.yaml`:

```sh
kubectl exec deploy/stend -- ./stend suite --vars cluster.env
kind delete cluster --name stend-example    # when done
```

The UI, http://localhost:18081, shows both runs as they go, since `cluster.yaml` mounts the tests
into the pod. The history of a run in the pod stays in the pod and goes with it.

What a stand of `.stend/stend.yaml` has and this has not: seeds, `remigrate` without a
`make remigrate` of your own, and coverage by itself: the counters have to be copied out of the pod.

Run the same `curl` after a change of the application (`kubectl set env`, `kubectl set image`), as
`kubectl rollout status` does not wait for the ports either.
