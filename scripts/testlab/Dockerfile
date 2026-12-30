# Runs the fake media services. The build context is backend/.
FROM golang:1.26.12-alpine AS builder
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /testlab ./cmd/testlab

FROM alpine:3.21
COPY --from=builder /testlab /testlab
USER nobody
ENTRYPOINT ["/testlab"]
