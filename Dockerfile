# Build stage
FROM golang:1.27.5-alpine AS builder

# Set working directory
WORKDIR /app

# Copy go mod files
COPY go.mod go.sum ./

# Download dependencies
ARG GOPROXY=https://proxy.golang.org,direct
RUN GOPROXY="$GOPROXY" go mod download

# Copy source code
COPY . .

# Build the application with static linking
RUN go test ./... && CGO_ENABLED=0 GOOS=linux go build -tags timetzdata -a -installsuffix cgo -ldflags '-extldflags "-static"' -o main .

# Runtime stage - using scratch for minimal image
FROM scratch

ARG VCS_REF=unversioned
LABEL org.opencontainers.image.revision=$VCS_REF

# Copy the statically linked binary
COPY --from=builder /app/main /main
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

# Include the license for the embedded Mermaid distribution
COPY third_party/mermaid/LICENSE /licenses/mermaid/LICENSE
COPY third_party/katex/LICENSE /licenses/katex/LICENSE

# Expose port
EXPOSE 8080

# Set environment variables
ENV PORT=8080
ENV CONTENT_DIR=/content

# Run the application
ENTRYPOINT ["/main"]
