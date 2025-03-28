param(
    [string]$ClusterName = "research-job-operator",
    [string]$Image = "ghcr.io/buljic/research-job-operator:e2e",
    [string]$CertManagerVersion = "v1.16.3",
    [string]$NodeImage = "kindest/node:v1.32.2"
)

$ErrorActionPreference = "Stop"

function Wait-ForCondition {
    param(
        [string]$Resource,
        [string]$Condition,
        [string]$Timeout = "180s"
    )

    kubectl wait --for="condition=$Condition" $Resource --timeout=$Timeout
}

if (-not (kind get clusters | Select-String -SimpleMatch $ClusterName)) {
    kind create cluster --name $ClusterName --image $NodeImage
}

kubectl cluster-info --context "kind-$ClusterName" | Out-Null

kubectl apply -f "https://github.com/cert-manager/cert-manager/releases/download/$CertManagerVersion/cert-manager.yaml"
kubectl wait --namespace cert-manager --for=condition=Available deployment/cert-manager --timeout=180s
kubectl wait --namespace cert-manager --for=condition=Available deployment/cert-manager-webhook --timeout=180s
kubectl wait --namespace cert-manager --for=condition=Available deployment/cert-manager-cainjector --timeout=180s

docker build -t $Image .
kind load docker-image $Image --name $ClusterName

kubectl apply -k config/default
kubectl set image deployment/research-job-operator-controller-manager `
    manager=$Image `
    -n research-job-operator-system
kubectl wait --namespace research-job-operator-system `
    --for=condition=Available deployment/research-job-operator-controller-manager `
    --timeout=180s

kubectl apply -f examples/success.yaml
Wait-ForCondition "experimentrun/demo-success" "Completed"

kubectl apply -f examples/failure.yaml
Wait-ForCondition "experimentrun/demo-failure" "Failed"

kubectl apply -f examples/timeout.yaml
Wait-ForCondition "experimentrun/demo-timeout" "TimedOut" "240s"

kubectl apply -f examples/minio.yaml
kubectl wait --for=condition=Available deployment/minio --timeout=180s
kubectl apply -f examples/artifact-upload.yaml
Wait-ForCondition "experimentrun/demo-artifact-upload" "Completed" "240s"
