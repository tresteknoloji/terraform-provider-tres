# Terraform Provider — Tres Cloud

Tres Cloud altyapısını Terraform ile yönetin. Tres REST API'sini (`/api/v1`, Bearer token) sarar.

> **Durum: derlendi + canlı test edildi.** `go mod tidy && go build` temiz derlenir; dev_overrides ile
> canlı Tres API'sine karşı **tam yaşam döngüsü** doğrulandı (`apply` → gerçek sunucu + IP + root parola,
> `destroy` → siler). Terraform Registry yayını için aşağıya bakın.

## Kaynaklar / veri kaynakları
| Tür | Ad | Açıklama |
|---|---|---|
| resource | `tres_server` | Bulut sunucu (create/read/delete; çoğu alan değişince replace) |
| resource | `tres_ssh_key` | SSH anahtarı |
| resource | `tres_floating_ip` | Taşınabilir IP (`server` ile bağla, `rdns` ile reverse DNS) |
| resource | `tres_firewall` | Güvenlik duvarı grubu (iç içe `rule` blokları; create/update/delete) |
| resource | `tres_snapshot` | Sunucu anlık görüntüsü |
| resource | `tres_network` | Özel ağ (VPC / VXLAN) |
| resource | `tres_database` | Yönetilen veritabanı — MySQL / PostgreSQL / Valkey / MongoDB (create/resize/backup/firewall/delete) |
| data | `tres_server_type` | Paket adını id'ye çözer |

Sonraki: blok depolama modeli eklendiğinde `tres_volume`.

## Kimlik doğrulama
Panel › **API & Terraform**'dan `tres_...` token üretin.
```hcl
provider "tres" {
  token = "tres_..."        # ya da: export TRES_TOKEN=tres_...
  # endpoint = "https://tresteknoloji.com/api/v1"   # varsayılan
}
```

## Kullanım
`examples/main.tf`'e bakın:
```hcl
resource "tres_ssh_key" "default" {
  name       = "terraform"
  public_key = file("~/.ssh/id_ed25519.pub")
}

resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"      # bölge adı/slug — id değil
  image       = "ubuntu-24.04"  # OS slug
  server_type = "TRS-1"         # paket adı — id değil
  ssh_keys    = [tres_ssh_key.default.id]
}
```

> **İsimle, id değil.** `location`, `image`, `server_type` hep okunur değer alır (name-not-id idiom); API isimden
> çözer. Geçerli değerler: `GET /api/v1/locations · /images · /server-types`. `tres_server_type` data source'u
> yalnız paketin özelliklerini/fiyatını okumak için kalır — sunucu oluşturmak için gerekmez.

## Yerel derleme + deneme
```bash
go mod tidy          # bağımlılıkları çöz
go build             # derle
make install         # ~/.terraform.d/plugins altına dev sürümü kur
```
`~/.terraformrc` ile dev override (registry'siz deneme):
```hcl
provider_installation {
  dev_overrides { "tresteknoloji/tres" = "/ABSOLUTE/PATH/terraform-provider-tres" }
  direct {}
}
```
Sonra `examples/` içinde `terraform plan` / `terraform apply`.

## Terraform Registry'ye yayın
1. Bu dizini **`terraform-provider-tres`** adıyla GitHub'a it (`github.com/tresteknoloji/terraform-provider-tres`).
2. GPG anahtarı üretip **public** kısmını Registry'ye, fingerprint'i GitHub secret'a (`GPG_FINGERPRINT`) ekle.
3. `docs/` üret: `make docs` (tfplugindocs).
4. Sürüm etiketle: `git tag v0.1.0 && git push --tags` → GitHub Action (goreleaser) imzalı release üretir.
5. [registry.terraform.io](https://registry.terraform.io) › Publish › GitHub reposunu bağla. Sonra:
   ```hcl
   terraform { required_providers { tres = { source = "tresteknoloji/tres" } } }
   ```

## Object Storage (S3-uyumlu)
Bucket/access-key **yönetimi** Tres REST API'sindedir (`/api/v1/object-storage/*`). **Veri düzlemi** S3-uyumludur:
bucket ve nesneleri standart **`aws` Terraform provider'ıyla** (S3 endpoint + access key) yönetin — bu provider'da
ayrı `tres_bucket` kaynağı yoktur (S3 ekosistemi olgun ve yaygın).

## Notlar
- Kimlik `uuid` (marka-güvenli; iç `netlen_id` sızmaz).
- `tres_server.root_password` yalnız oluşturmada döner — SSH anahtarı önerilir.
- `tres_database`: `plan_id` (GET `/api/v1/database-types`) motor+sürüm+compute'u belirler; değiştirmek **yeniden boyutlandırır** (aynı motor, veri korunur). `disk_gb` yalnız büyütülebilir. `password`/`uri` **hassas** (state'te şifreli tutun). Erişim varsayılan **kapalı** — bağlanmak için `allowed_ips`'e IP/CIDR ekleyin. `db_name`/`db_user` değişince yeniden oluşturulur (replace).
- API şeması: `https://tresteknoloji.com/api/v1/openapi.json` · Belgeler: `https://tresteknoloji.com/api`
