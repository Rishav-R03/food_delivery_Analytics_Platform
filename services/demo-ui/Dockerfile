# The demo console is static files plus an nginx reverse proxy: no build step,
# no Node.js, no framework.
FROM nginx:1.29-alpine

COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY public/ /usr/share/nginx/html/

EXPOSE 80
