# Build the manager binary
FROM registry.access.redhat.com/ubi9/go-toolset:1.26 as builder

WORKDIR /workspace
# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
COPY operator/go.mod operator/go.sum ./
RUN go mod download || (sleep 5 && go mod download) || (sleep 10 && go mod download)

# Build from the repository root; package the canonical operand Helm chart.
COPY operator/cmd/ cmd/
COPY operator/api/ api/
COPY operator/internal/ internal/

# Build
USER root
RUN CGO_ENABLED=1 GOEXPERIMENT=strictfipsruntime GOOS=linux go build -a -o manager cmd/main.go

# Runtime
FROM registry.access.redhat.com/ubi9/ubi-minimal:9.8

WORKDIR /
COPY --from=builder /workspace/manager .
COPY charts/training-service/ /opt/charts/training-service/
USER 65532:65532

ENTRYPOINT ["/manager"]
