# Research Job Operator

A Kubernetes operator for running reproducible experiment workloads as custom resources. The idea is simple: instead of hand-managing Jobs, retries, cleanup, and status tracking for every experiment, you declare an `ExperimentRun` and the operator reconciles the cluster until the run is completed, failed, or timed out.

It does not run experiments itself. It manages Kubernetes Jobs that run whatever image the experiment needs, retries failed attempts, tracks status on the custom resource, and optionally collects artifacts into an S3-compatible bucket after success.

## How it works

Users provide the experiment image, command, environment variables, parallelism, completion count, retry limit, timeout, and an optional artifact path:

```yaml
apiVersion: research.imad.dev/v1alpha1
kind: ExperimentRun
metadata:
  name: psp-benchmark-small
spec:
  image: ghcr.io/buljic/psp-runner:latest
  command:
    - python
    - run_experiment.py
  parallelism: 3
  completions: 10
  retries: 2
  timeoutSeconds: 900
  artifactPath: s3://research-results/psp-benchmark-small
  env:
    DATASET_SIZE: small
    TARGET_RPS: "12000"
```

Artifact collection can be enabled with a PVC plus an S3-compatible destination:

```yaml
spec:
  artifact:
    localPath: /artifacts
    destination: s3://research-results/demo-artifact-upload
    retention: Retain
    pvc:
      storage: 1Gi
    upload:
      enabled: true
      image: minio/mc:RELEASE.2024-11-21T17-21-54Z
      endpointSecretRef:
        name: artifact-s3
```

The operator writes the result back to the `ExperimentRun`:

```yaml
status:
  phase: Completed
  succeeded: 10
  failed: 0
  active: 0
  startedAt: "2025-03-25T18:00:00Z"
  finishedAt: "2025-03-25T18:12:40Z"
  artifactLocation: s3://research-results/psp-benchmark-small
  conditions:
    - type: Completed
      status: "True"
      reason: AllJobsSucceeded
```

Phases: `Pending`, `Running`, `CollectingArtifacts`, `Completed`, `Failed`, `TimedOut`.

## Reconcile loop

For each `ExperimentRun`, the controller lists Jobs owned by the custom resource, creates the first Job when none exists, copies image, command, env, and artifact path into it, and keeps the counters fresh. It creates and mounts a PVC when artifact upload is enabled, and after the experiment succeeds it runs a second uploader Job against the S3-compatible destination. Owner references tie everything to the custom resource so garbage collection cleans up after it. Failed Jobs are retried until `spec.retries` is exhausted, then the run is marked `Failed`; runs longer than `spec.timeoutSeconds` become `TimedOut`; PVCs with `retention: Delete` are cleaned up.

## Webhooks and metrics

Defaulting and validation webhooks ship with the operator. Defaults include parallelism 1, completions 1, retries 1, timeout 600 seconds, artifact path `/artifacts`, retention `Retain`, and PVC storage 1Gi. The controller exposes custom Prometheus metrics on the controller-runtime endpoint: `experiment_runs_total`, `experiment_run_duration_seconds`, `experiment_run_failures_total`, `experiment_run_retries_total`, `experiment_run_active_jobs`.

## Failure scenarios

| Scenario | Expected Result |
| --- | --- |
| Job succeeds | Phase becomes `Completed` |
| Job exits non-zero | Retry is scheduled |
| Retries exhausted | Phase becomes `Failed` |
| Job runs too long | Phase becomes `TimedOut` |
| Artifact upload fails | Phase becomes `Failed` |
| Image cannot be pulled | Job fails and retry logic applies |
| Resource is deleted | Owned Jobs are garbage collected |

The controller tests cover these scenarios against the controller-runtime fake client, so they run anywhere without a cluster. The `scripts/e2e-kind.ps1` flow is the real proof: it creates a kind cluster, installs cert-manager, deploys the operator, and asserts the success, failure, and timeout demos behave as expected.

## Local development

Required tools: Go, Docker, kind, kubectl, make.

```bash
make test          # go fmt + vet
go test ./...      # reconcile + webhook tests
make kind-up
make install
make install-cert-manager
make deploy
make demo-success
make demo-failure
make demo-timeout
make demo-parallel
make demo-minio
make demo-artifact
make e2e-kind      # full kind smoke flow
```

Inspect a run with `kubectl get experimentruns` and `kubectl describe experimentrun demo-success`.

## Scope

Implemented: the `ExperimentRun` CRD, the job-managing controller with owner references and finalizers, retries, timeout handling, artifact PVCs and S3 upload Jobs, custom metrics, validation and defaulting webhooks, Kubernetes events, demo manifests, controller tests, and the kind e2e script.

Not done: it is a single-group API with no Helm chart, the artifact uploader only supports S3-compatible endpoints, and the demos use plain manifests rather than a packaged release flow. That is the honest boundary of the project.
