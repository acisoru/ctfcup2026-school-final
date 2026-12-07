FROM node:22-alpine AS ui
WORKDIR /build
COPY ui/package*.json ./
RUN npm ci
COPY ui/ ./
RUN npm run build

FROM python:3.13-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt && useradd --uid 10001 --create-home city
COPY city.py .
COPY release/ ./release/
COPY --from=ui /build/dist/ ./ui/dist/
RUN mkdir -p /data && chown city:city /data
USER city
ENV CITY_DATA=/data CITY_RELEASE=/app/release CITY_UI=/app/ui/dist CITY_PORT=8081
EXPOSE 8081
CMD ["python", "city.py", "serve"]
