# 两阶段构建：第一阶段编译，第二阶段只放编译好的程序
FROM golang:1.27-alpine AS build
WORKDIR /src
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=$GOPROXY CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -tags timetzdata -o /out/gateway ./cmd/gateway \
 && go build -o /out/mockllm ./cmd/mockllm

FROM alpine:3.22
WORKDIR /app
COPY --from=build /out/ ./
ENV TZ=Asia/Shanghai
EXPOSE 8090
CMD ["./gateway"]
