# Frankfurt host

`frankfurt.yaml` describes the `systemdesigner-frankfurt` stack in `eu-central-1`. It uses a public subnet in the existing default VPC, one t4g.micro, one encrypted 8 GiB gp3 root disk, and one Elastic IP. Standard CPU credits avoid surplus-credit charges. The site accepts HTTP and HTTPS and restricts SSH to one administrator IPv4.

Use the account-locked personal AWS runner and verify the configured account before making changes. For a replacement, select the standard AL2023 ARM64 AMI from `/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-arm64` in Frankfurt. Pass the AMI, the VPC, a public subnet, and the administrator's public `/32` to CloudFormation. Changing the administrator address later only requires updating `AdminCidr`.

## First release and certificate

Build the release as described in the README. Include `prepare-frankfurt` and `reload-nginx` from this directory. Connect using EC2 Instance Connect. Get the SSH host key marked `SYSTEMDESIGNER_SSH_HOST_KEY` from the AWS console output before the initial connection. Upload the release directory and run `sudo /tmp/<release>/prepare-frankfurt /tmp/<release>`. This enables the API and starts nginx with an HTTP endpoint for ACME challenges.

To cut over from an existing HTTPS host, keep its normal HTTP redirect and add a more specific `/.well-known/acme-challenge/` location on port 80. Point only that location at the new host. Reload nginx after `nginx -t`. Check that the challenge path works through both public names before obtaining the certificate on Frankfurt.

```sh
sudo certbot certonly --webroot \
    -w /var/lib/systemdesigner/acme -d system.aditya-r.com -d www.system.aditya-r.com \
    --noninteractive --agree-tos --register-unsafely-without-email --max-log-backups 20
sudo install -m 0644 /tmp/<release>/systemdesigner.nginx /etc/nginx/conf.d/systemdesigner.conf
sudo nginx -t
sudo systemctl reload nginx
sudo systemctl enable --now certbot-renew.timer
sudo certbot renew --dry-run --cert-name system.aditya-r.com --no-random-sleep-on-renew
```

Check the new host with `curl --resolve system.aditya-r.com:443:<new-ip> https://system.aditya-r.com/api/healthz -w '%{http_code}\n'`. Repeat for `www.system.aditya-r.com`. Test creating a system, starting it, and reading WebSocket metrics through the new address. Restore the original nginx configuration on the old host once the new certificate passes validation.

## DNS and rollback

Edit only the `system` and `www.system` A records in the GoDaddy zone for `aditya-r.com`. Point both to the stack's `PublicIp` output. The current Frankfurt address is `3.68.250.102`. The Mumbai address during cutover was `3.7.44.92`. Keep Mumbai serving for at least the previous DNS TTL of 3,600 seconds. Query both authoritative nameservers and confirm a normal HTTPS request reaches Frankfurt before retiring Mumbai. For a rollback during the overlap, restore the two previous A values. After releasing the Mumbai address, assign a new public IP to the host before using it again.

The application has no persistent database. The source and release artifacts rebuild the service, and ACME can issue a replacement certificate. Keep any Mumbai volume backup and Elastic IP only for the agreed recovery period because both continue to cost money after the instance stops.

## Host updates

nginx, Certbot, and the base OS use Amazon Linux packages. Review updates with `sudo dnf check-update --releasever=latest --security`. Apply updates and reboot during a maintenance window when the kernel requires it.
