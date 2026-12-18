# The image of the application in the stand: the binary build.run of
# .stend/stend.yaml made on this machine. alpine has the shell that
# reset.remigrate runs its command with.
FROM alpine:3.24
COPY bin/orders-api /orders-api
EXPOSE 8080
ENTRYPOINT ["/orders-api"]
