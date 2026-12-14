# System Designer

The Go API runs the simulations shown in the [React frontend](https://github.com/adityaranganathan/systemdesigner-ui). The application keeps each graph and its metrics in memory. An idle graph expires 30 minutes after its last request or WebSocket disconnect. Closing the final WebSocket stops the run. A restart clears the in-memory graphs, and the frontend creates a fresh graph when needed.

## Local development

Run `go run .` for the API on port 5000. Run `npm ci` and `npm run dev` in the frontend repository. Check the API with `go vet ./...`, `go test ./...` and `go test -race ./...`.

## Deploy

System Designer uses one EC2 instance, nginx, and the `systemdesigner` systemd service. The service listens on loopback. nginx serves the React build and proxies the API and WebSocket traffic. The nginx config in `deploy/` uses the existing Certbot paths for both public names.

Build the binary and the frontend off the host. Run this from the backend repository with the frontend checkout next to it.

```sh
release=$(date -u +%Y%m%dT%H%M%SZ)
stage=$(mktemp -d)
mkdir "$stage/$release"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$stage/$release/systemdesigner" .
(cd ../systemdesigner-ui && npm ci && npm run build)
cp -R ../systemdesigner-ui/dist "$stage/$release/web"
cp deploy/systemdesigner.service deploy/systemdesigner.nginx "$stage/$release/"
tar -C "$stage" -czf "$stage/$release.tar.gz" "$release"
```

Use EC2 Instance Connect for SSH. The Frankfurt Graviton host uses `GOARCH=arm64`. Use `GOARCH=amd64` for the Mumbai rollback host.

```sh
host=ec2-user@system.aditya-r.com
scp -r "$stage/$release" deploy/activate "$host:/tmp/"
ssh "$host" "sudo /tmp/activate /tmp/$release /etc/nginx/conf.d/systemdesigner.conf"
```

Pass the Frankfurt vhost path as the second argument. Omit it for Mumbai. It saves the previous unit, vhost, and release pointer under `/opt/systemdesigner/backups/$release`, then switches to the new release. It runs nginx validation and checks health on loopback and through TLS. It restores the prior state if activation fails. Keep the current release and the last working release when pruning older builds and backups.

## Operate and recover

```sh
sudo systemctl status systemdesigner
sudo systemctl restart systemdesigner
sudo journalctl -u systemdesigner -n 50 --no-pager
sudo journalctl -u systemdesigner -f
sudo tail -50 /var/log/nginx/error.log
curl -fsS -o /dev/null -w '%{http_code}\n' https://system.aditya-r.com/api/healthz
sudo systemctl list-timers --all | grep certbot-renew
sudo journalctl -u certbot-renew.service -n 30 --no-pager
```

Health returns HTTP 204. systemd starts the service at boot and waits 15 seconds before restarting after a crash. Application logs use the bounded system journal. The host rotates nginx logs daily. Keep `certbot-renew.timer` enabled and active.

To roll back after a successful activation, set `release` to the activation you want to undo. Run the following on the host. On Mumbai use `/etc/nginx/sites-available/default` for `vhost`. An empty `previous-release` on Mumbai means the saved unit and vhost point to the original files under `/projects`.

```sh
backup="/opt/systemdesigner/backups/$release"
vhost=/etc/nginx/conf.d/systemdesigner.conf
previous=$(sudo cat "$backup/previous-release")
if [ -n "$previous" ]; then
  sudo ln -s "$previous" /opt/systemdesigner/rollback-next
  sudo mv -Tf /opt/systemdesigner/rollback-next /opt/systemdesigner/current
else
  sudo unlink /opt/systemdesigner/current
fi
sudo install -m 0644 "$backup/systemdesigner.service" /etc/systemd/system/systemdesigner.service
sudo install -m 0644 "$backup/nginx.conf" "$vhost"
sudo nginx -t
sudo systemctl daemon-reload
sudo systemctl restart systemdesigner
sudo systemctl reload nginx
```

For a 502, check `sudo ss -ltnp 'sport = :5000'`, the systemd status, and the nginx error log. If the service repeatedly fails, read its journal before restarting it. Check disk with `df -h /` and memory with `free -m`.

## Hosting

The November 2026 Mumbai baseline for the t2.micro, 8 GiB gp2 disk, and one public IPv4 was about $13.44. At December 2026 AWS On-Demand rates, a t4g.micro with 8 GiB gp3 and one IPv4 comes to about $11.27/month in Frankfurt or $8.36 in Mumbai for 720 hours, before taxes and traffic charges. The Mumbai host uses Amazon Linux 2, which reached end of support on 30 June 2026. Frankfurt uses Amazon Linux 2023 on ARM64. See [Frankfurt provisioning and cutover](deploy/FRANKFURT.md).
