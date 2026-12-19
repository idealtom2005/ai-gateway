# 前端镜像，两阶段：第一阶段用 Node 把 React 代码编译成静态文件（HTML、JS、CSS），
# 第二阶段只放 nginx 和这些静态文件，最后的镜像里没有 Node 和源码。

# ---------- 第一阶段：编译 ----------
FROM node:24-alpine AS build
WORKDIR /src
# 国内装依赖走镜像源；在国外可以 --build-arg NPM_REGISTRY=https://registry.npmjs.org
ARG NPM_REGISTRY=https://registry.npmmirror.com
# 先只拷 package.json 和锁文件装依赖：只改页面不改依赖时，这一层用缓存
COPY package.json package-lock.json ./
RUN npm ci --registry=$NPM_REGISTRY
COPY . .
RUN npm run build

# ---------- 第二阶段：nginx 托管 ----------
FROM nginx:1.29-alpine
COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=build /src/dist /usr/share/nginx/html
EXPOSE 80
