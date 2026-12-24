FROM --platform=$BUILDPLATFORM golang:1-alpine AS build
WORKDIR /src
COPY go.mod *.go *.html sw.js ./
COPY icons ./icons
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /nextport .

FROM scratch
COPY --from=build /nextport /nextport
ENV GOMEMLIMIT=12MiB GOGC=50 GOMAXPROCS=1
EXPOSE 7070
ENTRYPOINT ["/nextport"]
