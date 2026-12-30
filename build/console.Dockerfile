FROM node:26-alpine AS builder
WORKDIR /src
COPY console/package.json console/package-lock.json ./
RUN npm ci
COPY console/ ./
RUN npm run build

FROM nginxinc/nginx-unprivileged:stable-alpine
COPY build/nginx.conf /etc/nginx/nginx.conf
COPY --from=builder /src/dist /usr/share/nginx/html
USER 101:101
EXPOSE 8080
