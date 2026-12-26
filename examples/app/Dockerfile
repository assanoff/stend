FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /app .

FROM alpine:3.24
COPY --from=build /app /usr/bin/app
EXPOSE 8080
CMD ["app"]
