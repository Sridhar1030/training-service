# Build the manager binary
FROM registry.access.redhat.com/ubi9/go-toolset:1.26 as builder

WORKDIR /workspace
# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
COPY go.mod go.sum ./
RUN go mod download || (sleep 5 && go mod download) || (sleep 10 && go mod download)

# Copy the go source
COPY cmd/ cmd/
COPY api/ api/
COPY internal/ internal/

# Build
USER root
RUN CGO_ENABLED=1 GOEXPERIMENT=strictfipsruntime GOOS=linux go build -a -o manager cmd/main.go

# Runtime
FROM registry.access.redhat.com/ubi9/ubi-minimal:9.8

WORKDIR /
COPY --from=builder /workspace/manager .
# Operand manifests are baked into the image once deployOperand is
# implemented (see internal/controller/trainingservice_controller.go).
# COPY manifests/ /opt/manifests-template/
USER 65532:65532

ENTRYPOINT ["/manager"]
