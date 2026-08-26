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
| resource | `tres_bucket` | S3-uyumlu nesne depolama bucket'ı (ad/public/kota; `endpoint`+`region` döner) |
| resource | `tres_object_storage_key` | S3 erişim anahtarı (`access_key`+`secret_key`+`endpoint`+`region`) |
| data | `tres_server_type` | Paket adını id'ye çözer |
| data | `tres_database_plan` | Motor + sürüm + boyutu (ram_gb) `plan_id`'ye çözer (`tres_database` için) |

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
**Kontrol düzlemi** (bucket + erişim anahtarı) bu provider'da: `tres_bucket` ve `tres_object_storage_key`. Anahtar
kaynağı `access_key` + `secret_key` + `endpoint` + `region` döndürür — bunları **veri düzlemi** için standart **`aws`
provider'ına** verip nesne/policy/lifecycle işlemlerini yapın (S3 ekosistemi olgun; bunları yeniden yazmıyoruz):
```hcl
resource "tres_object_storage_key" "app" {}
resource "tres_bucket" "assets" { name = "app-assets" }

provider "aws" {
  access_key                  = tres_object_storage_key.app.access_key
  secret_key                  = tres_object_storage_key.app.secret_key
  region                      = tres_object_storage_key.app.region
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  s3_use_path_style           = true
  endpoints { s3 = tres_object_storage_key.app.endpoint }
}
```

## Notlar
- Kimlik `uuid` (marka-güvenli; iç `netlen_id` sızmaz).
- `tres_server.root_password` yalnız oluşturmada döner — SSH anahtarı önerilir.
- `tres_database`: `plan_id` motor+sürüm+compute'u belirler — `data.tres_database_plan` (engine+version+ram_gb) ile çözebilir ya da GET `/api/v1/database-types`'tan bakabilirsin. Değiştirmek **yeniden boyutlandırır** (aynı motor **ve sürüm** olmalı; veri korunur — sürüm değişimi API'de reddedilir). `disk_gb` yalnız büyütülebilir. `password`/`uri` **hassas** (state'te şifreli tutun). Erişim varsayılan **kapalı** — bağlanmak için `allowed_ips`'e IP/CIDR ekleyin. `db_name`/`db_user` değişince yeniden oluşturulur (replace).
- `tres_object_storage_key.secret_key` **yalnız oluşturmada** döner (hassas; içe aktarımda geri alınamaz). `tres_bucket` ayarları (`name`/`public`/`quota_gb`) oluşturmada sabittir (API güncelleme ucu yok → değişince replace); `force_destroy=true` olmadıkça dolu bucket silinmez (veri korunur).
- API şeması: `https://tresteknoloji.com/api/v1/openapi.json` · Belgeler: `https://tresteknoloji.com/api`
