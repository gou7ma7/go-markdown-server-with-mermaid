# Build stage
FROM golang:1.21-alpine AS builder

# Set working directory
WORKDIR /app

# Install git (needed for go mod download)
RUN apk add --no-cache git ca-certificates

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

# Copy the statically linked binary
COPY --from=builder /app/main /main
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

# Include the license for the embedded Mermaid distribution
COPY third_party/mermaid/LICENSE /licenses/mermaid/LICENSE
COPY third_party/katex/LICENSE /licenses/katex/LICENSE

# Copy sample content files (includes both .md and .css files)
COPY content/ /content/

# Expose port
EXPOSE 8080

# Set environment variables
ENV PORT=8080
ENV CONTENT_DIR=/content

# Run the application
ENTRYPOINT ["/main"]
