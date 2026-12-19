
<div align="center">

<img width="1317" height="494" alt="story2gherkin-logo (1)" src="https://github.com/user-attachments/assets/52c08739-7b97-44b3-bcac-939d54bd23f3" />

# Story2Gherkin

**Mengubah user story menjadi draft skenario pengujian Gherkin dengan bantuan LLM.**

![React](https://img.shields.io/badge/Frontend-React-149ECA?style=flat-square&logo=react&logoColor=white)
![Go](https://img.shields.io/badge/Backend-Go%20%2B%20Gin-00ADD8?style=flat-square&logo=go&logoColor=white)
![Python](https://img.shields.io/badge/AI-Python%20%2B%20FastAPI-009688?style=flat-square&logo=fastapi&logoColor=white)
![PostgreSQL](https://img.shields.io/badge/Database-PostgreSQL-4169E1?style=flat-square&logo=postgresql&logoColor=white)
![Status](https://img.shields.io/badge/Status-Dalam%20Pengembangan-F4B400?style=flat-square)

[Tentang](#tentang-proyek) · [Instalasi](#instalasi-dan-konfigurasi) · [Menjalankan](#menjalankan-aplikasi) · [API](#api) · [Testing](#pengujian)

</div>

---

## Daftar Isi

- [Tentang Proyek](#tentang-proyek)
- [Fitur](#fitur)
- [Arsitektur](#arsitektur)
- [Teknologi](#teknologi)
- [Struktur Repository](#struktur-repository)
- [Prasyarat](#prasyarat)
- [Instalasi dan Konfigurasi](#instalasi-dan-konfigurasi)
- [Menjalankan Aplikasi](#menjalankan-aplikasi)
- [API](#api)
- [Pengujian](#pengujian)
- [CI/CD](#cicd)
- [Kontribusi Tim](#kontribusi-tim)
- [Kendala Umum](#kendala-umum)
- [Dokumentasi Lain](#dokumentasi-lain)
- [Referensi](#referensi)

## Tentang Proyek

Story2Gherkin membantu System Analyst dan QA menyusun skenario pengujian berformat
**Gherkin**. Pengguna memberikan user story, daftar elemen GUI, dan gambaran alur (free
scenario). Sistem kemudian menghasilkan draft skenario `Given–When–Then` untuk ditinjau,
dikoreksi, dan divalidasi.

Repository ini menyatukan tiga bagian aplikasi:

- **Frontend:** antarmuka React untuk System Analyst dan QA.
- **Backend:** REST API Go untuk autentikasi, otorisasi per role, orkestrasi, dan penyimpanan PostgreSQL.
- **AI service:** layanan Python untuk generator LLM, generator rule-based (pembanding), dan validator Gherkin.

Hasil AI merupakan draft. Sintaks Gherkin yang valid tetap perlu ditinjau untuk memastikan
kesesuaiannya dengan aturan bisnis.

## Fitur

Aplikasi memiliki dua role. Role dipilih saat registrasi dan menentukan halaman serta endpoint
yang dapat diakses.

### System Analyst (`system_analyst`)

| Fitur | Halaman | Keterangan |
| --- | --- | --- |
| Generate scenario | `/generate` | Input user story, elemen GUI (1–30), dan free scenario. Hasil berisi maksimal 6 skenario bertag `positive`/`negative`/`edge` beserta persentase cakupan elemen GUI. |
| Review scenario | `/review` | Mengoreksi Gherkin di editor, memvalidasi sintaks dan struktur, menyimpan koreksi, dan mengunduh file `.feature`. |
| End-to-end test | panel di `/review` | Menjalankan langkah skenario di browser headless (Chromium via chromedp) terhadap URL aplikasi yang diuji, lalu menyimpan riwayat 10 run terakhir. |
| History | `/history`, `/history/:id` | Riwayat permintaan generate dan hasilnya. |

### Akun dan autentikasi

- Registrasi dengan pilihan role, login, logout, dan reset password lewat email.
- Password 8 karakter sampai 72 byte, memuat huruf besar dan kecil, tanpa spasi.
- Access token berlaku 15 menit dan refresh token 7 hari. Tautan reset password berlaku 15 menit
  dan hanya dapat dipakai sekali.

### Quality Assurance (`qa`)

| Fitur | Halaman | Keterangan |
| --- | --- | --- |
| Golden Dataset | `/evaluation/golden-dataset` | Upload, ubah, dan hapus dataset referensi dalam format JSON. |
| Run Evaluation | `/evaluation` | Menjalankan generator LLM dan rule-based untuk setiap item dataset, lalu memvalidasi keduanya dengan validator yang sama. |
| Evaluation Report | `/evaluation/reports/:runId` | Ringkasan metrik, hasil per kasus, unduhan CSV, dan penghapusan report yang sudah selesai. |

**Metrik evaluasi** per metode (LLM dan rule-based):

- **Validation %**: persentase kasus dengan Gherkin valid. Penyebutnya seluruh kasus.
- **GUI coverage %**: rata-rata persentase elemen GUI yang muncul di teks step.
- **Acceptance criteria precision/recall/F1**: dihitung dengan pencocokan leksikal antara
  acceptance criteria dan step `When`/`Then`. Sebuah criterion dianggap cocok bila minimal 60% kata
  pentingnya muncul. Pencocokan ini belum mengenali sinonim.

Status per kasus: `PASS` (valid, coverage 100%), `WARN` (valid, coverage < 100%), `FAIL` (tidak valid).
Golden Gherkin disimpan sebagai referensi; belum ada skor kesamaan semantik terhadapnya.

### Halaman publik

`/` (beranda), `/about`, `/documentation`, `/login`, `/register`, `/forgot-password`, `/reset-password`.

## Arsitektur

```mermaid
flowchart LR
    UI["Frontend React"] --> API["Backend Go Gin"]
    API --> DB[("PostgreSQL")]
    API --> AI["AI service FastAPI"]
    AI --> MODEL["Ollama / OpenRouter"]
    API --> BROWSER["Chromium headless<br/>(end-to-end test)"]
```

- Browser hanya berkomunikasi dengan backend Go. Pada image produksi, nginx frontend meneruskan
  `/api/` ke backend.
- Backend memanggil AI service dengan header `X-AI-Service-Key`. Key internal ini berbeda dari JWT
  pengguna dan tidak pernah dikirim ke browser.
- AI service memproses satu permintaan generate LLM pada satu waktu. Permintaan lain saat generator
  sibuk mendapat HTTP 503. Generate rule-based dan validate tidak memakai antrean ini.
- Run Evaluation berjalan di goroutine dalam proses backend. Frontend membaca progres setiap 1,5 detik.

### Alur generate

1. Backend memvalidasi input, mencatat `generation_request` berstatus `PENDING`, lalu memanggil AI service.
2. AI service meminta model menulis satu blok `Feature`. Teks diparse
   dengan parser Gherkin resmi. Bila ditolak, model diberi umpan balik dan dicoba sekali lagi.
3. Backend mencoba pemanggilan hingga 3 kali hanya bila AI service tidak tersedia. Timeout tidak
   diulang agar total waktu tidak melewati batas proxy.
4. Backend memeriksa struktur hasil, menghitung cakupan GUI, menyimpan `gherkin_scenario`, lalu
   mengubah status permintaan menjadi `SUCCESS` atau `FAILED`.

## Teknologi

| Kebutuhan | Teknologi |
| --- | --- |
| Frontend | React 19, TypeScript, Vite, React Router, lucide-react |
| Backend | Go 1.26, Gin, GORM, samber/do (dependency injection) |
| Database | PostgreSQL (Docker Compose memakai `postgres:16-alpine`) |
| Autentikasi | JWT, refresh token, bcrypt, reset password via SMTP |
| AI service | Python, FastAPI, Pydantic, HTTPX |
| Model runtime | Ollama (default) atau OpenRouter |
| Validasi skenario | `gherkin-official` (parser Gherkin resmi) |
| End-to-end test | chromedp + Chromium |
| Pengujian | Go testing, Godog, pytest, pytest-bdd, behave |
| Deployment | Docker Compose, GitHub Actions, Coolify |

## Struktur Repository

```text
Story2Gherkin/
├── .github/
│   ├── ISSUE_TEMPLATE/
│   └── workflows/               # ci.yml, cd.yml
├── docker-compose.yml
├── golden-dataset.json          # Contoh dataset untuk Run Evaluation
├── docs/                        # Dokumentasi fitur, BDD, dan analisis
├── frontend/
│   ├── Docker/Dockerfile        # Build Vite + nginx
│   ├── nginx.conf               # Proxy /api/ ke backend
│   └── src/
│       ├── pages/               # Halaman per fitur
│       ├── components/          # Layout, editor review, panel E2E, guard role
│       ├── services/            # Klien API per fitur
│       └── hooks/
├── backend/
│   ├── cmd/main.go              # Entry point API
│   ├── config/                  # Database, logger, email
│   ├── database/
│   │   ├── entities/            # Entity GORM
│   │   ├── migration.go         # AutoMigrate saat startup
│   │   ├── golden_dataset_template.json
│   │   └── seed_golden_dataset.sql
│   ├── middlewares/             # Autentikasi JWT dan CORS
│   ├── modules/
│   │   ├── auth/                # Register, login, refresh, reset password
│   │   ├── user/
│   │   └── scenario/            # Generate, review, history, golden dataset,
│   │                            # evaluation run/report, end-to-end test
│   ├── pkg/                     # Helper, konstanta, respons API
│   ├── providers/core.go        # Wiring dependency
│   ├── docker/Dockerfile
│   ├── .env.example
│   └── test/                    # Unit, integrasi PostgreSQL, dan BDD (Godog)
└── ai-service/
    ├── app/
    │   ├── main.py              # Aplikasi FastAPI
    │   ├── api/routes/          # health, generate, review (validate)
    │   ├── clients/             # Ollama dan OpenRouter
    │   ├── core/config.py       # Pembacaan environment
    │   ├── schemas/
    │   └── services/            # generator, prompts, rule_based, validation,
    │                            # vocabulary
    ├── tests/                   # unit, api, bdd (pytest-bdd), features (behave)
    ├── Docker/Dockerfile
    ├── .env.example
    ├── requirements.txt
    └── requirements-dev.txt
```

## Prasyarat

| Perangkat lunak | Keterangan |
| --- | --- |
| Git | Mengambil kode dan mengelola branch |
| Go | Sesuai `backend/go.mod`, saat ini `1.26.5`. Go `1.21+` dengan `GOTOOLCHAIN=auto` (default) mengunduh versi ini otomatis |
| Python | `3.11+`; image Docker dan CI memakai `3.12` |
| Node.js dan npm | Node.js `22.12+` atau `24` (CI dan image Docker memakai `24`) |
| PostgreSQL | Database lokal yang sudah berjalan, atau lewat Docker Compose |
| Ollama | Untuk inferensi model lokal; tidak diperlukan bila memakai OpenRouter |
| Chrome/Chromium | Hanya untuk fitur end-to-end test saat backend dijalankan langsung di host |
| Docker | Opsional, untuk menjalankan seluruh stack dengan Compose |

Unit test yang memakai mock tidak memerlukan GPU, model, maupun koneksi ke provider LLM.

## Instalasi dan Konfigurasi

Ada dua cara memasang aplikasi:

- **Langsung di host (pengembangan):** ikuti langkah 1–7, lalu [Opsi A](#opsi-a--langsung-di-host-pengembangan).
- **Docker Compose:** ikuti langkah 1, 3, dan 7, lalu [Opsi B](#opsi-b--docker-compose). Go, Python,
  Node.js, dan PostgreSQL tidak perlu dipasang di host.

Contoh berikut menggunakan **Windows PowerShell**. Di Linux/macOS, ganti `Copy-Item` dengan `cp` dan
`.\.venv\Scripts\python.exe` dengan `.venv/bin/python`; secret dapat dibuat dengan `openssl rand -base64 32`.

### 1. Ambil repository

```powershell
git clone https://github.com/AgilePemdigi-2026/Story2Gherkin.git
cd Story2Gherkin
```

### 2. Siapkan PostgreSQL

Buat database bila belum ada:

```sql
CREATE DATABASE story2gherkin;
```

Perintah itu dapat dijalankan dari pgAdmin atau `psql`:

```powershell
psql -U postgres -h 127.0.0.1 -c "CREATE DATABASE story2gherkin;"
```

Backend menjalankan `CREATE EXTENSION IF NOT EXISTS "uuid-ossp"` dan migrasi tabel secara
otomatis saat start. Akun PostgreSQL yang dipakai perlu izin membuat extension dan tabel. Bila
tidak, aktifkan extension secara manual dengan akun yang berwenang.

### 3. Buat secret

```powershell
$secretBytes = New-Object byte[] 32
$rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
$rng.GetBytes($secretBytes)
[Convert]::ToBase64String($secretBytes)
$rng.Dispose()
```

Jalankan dua kali untuk memperoleh `JWT_SECRET` dan `AI_SERVICE_KEY` yang berbeda.
`AI_SERVICE_KEY` minimal 32 karakter dan harus sama di backend dan AI service; AI service
menolak start bila key terlalu pendek atau masih berupa placeholder.

### 4. Environment backend

```powershell
Copy-Item backend/.env.example backend/.env
```

Sesuaikan `backend/.env`:

```dotenv
APP_NAME=Story2Gherkin
APP_ENV=localhost
IS_LOGGER=true
GOLANG_PORT=8888

DB_HOST=127.0.0.1
DB_USER=postgres
DB_PASS=GANTI_DENGAN_PASSWORD_DATABASE
DB_NAME=story2gherkin
DB_PORT=5432

JWT_SECRET=GANTI_DENGAN_SECRET_JWT_ACAK
AI_SERVICE_URL=http://127.0.0.1:8001
AI_SERVICE_KEY=GANTI_DENGAN_SECRET_INTERNAL_ACAK
AI_SERVICE_TIMEOUT_SECONDS=270

FRONTEND_URL=http://localhost:5173
SMTP_HOST=smtp.gmail.com
SMTP_PORT=587
SMTP_SENDER_NAME="Story2Gherkin"
SMTP_AUTH_EMAIL=email-pengirim@gmail.com
SMTP_AUTH_PASSWORD=GANTI_DENGAN_APP_PASSWORD
```

- `DB_HOST=postgres` pada `.env.example` hanya berlaku di jaringan Docker Compose. Untuk
  PostgreSQL lokal, gunakan `127.0.0.1`.
- Backend membaca `.env` dari direktori kerja dan berhenti bila file tidak ditemukan.
- `JWT_SECRET` wajib diisi. Bila kosong, backend tetap berjalan dengan secret bawaan yang tidak aman.
- `AI_SERVICE_TIMEOUT_SECONDS` berupa bilangan bulat 1–290 dan harus lebih besar dari
  `LLM_TIMEOUT_SECONDS` di AI service.
- `FRONTEND_URL` dan SMTP hanya diperlukan untuk email reset password. `FRONTEND_URL` belum ada di
  `.env.example`, jadi tambahkan sendiri; di luar localhost nilainya harus memakai HTTPS. Untuk
  Gmail, gunakan App Password.
- `E2E_ALLOW_PRIVATE_TARGETS=true` (opsional) mengizinkan end-to-end test ke `localhost`. Gunakan
  hanya untuk pengembangan lokal.

### 5. Environment AI service

```powershell
Copy-Item ai-service/.env.example ai-service/.env
```

Variabel utama `ai-service/.env`:

| Variabel | Keterangan |
| --- | --- |
| `LLM_PROVIDER` | `ollama` (default) atau `openrouter` |
| `OLLAMA_URL` | Alamat Ollama yang dapat dijangkau AI service, mis. `http://127.0.0.1:11434` |
| `OLLAMA_MODEL` | Wajib saat memakai Ollama; harus sama dengan nama di `ollama list` |
| `OLLAMA_NUM_CTX` / `OLLAMA_NUM_PREDICT` | Context window dan batas token keluaran. `.env.example` memakai `8192` / `4096` |
| `OLLAMA_THINK` | `false` (default) mematikan mode thinking agar model seperti Qwen3 lebih cepat |
| `OPENROUTER_API_KEY`, `OPENROUTER_MODEL` | Wajib hanya bila `LLM_PROVIDER=openrouter` |
| `OPENROUTER_FALLBACKS`, `OPENROUTER_PROVIDER_ORDER`, `OPENROUTER_REASONING_EFFORT`, `OPENROUTER_MAX_TOKENS` | Opsi OpenRouter tambahan |
| `LLM_TIMEOUT_SECONDS` | Total waktu satu generate termasuk retry internal, 1–300 detik (default 240). Harus lebih kecil dari `AI_SERVICE_TIMEOUT_SECONDS` backend (default 270), yang harus lebih kecil dari `proxy_read_timeout` nginx (300s) |
| `AI_SERVICE_KEY` | Sama dengan nilai di `backend/.env` |

Simpan nilai asli hanya di `.env` lokal. Commit `.env.example` dengan placeholder saja; bila secret
sudah ter-push, ganti nilainya.

### 6. Pasang dependency

```powershell
cd backend
go mod download
cd ..

cd ai-service
python -m venv .venv
.\.venv\Scripts\python.exe -m pip install -r requirements-dev.txt
cd ..

cd frontend
npm ci
cd ..
```

`requirements-dev.txt` sudah memuat `requirements.txt` beserta pytest. Untuk runtime saja,
gunakan `requirements.txt`.

### 7. Siapkan model (Ollama)

```powershell
ollama --version
ollama pull <nama-model>
ollama list
```

Gunakan model yang sama dengan `OLLAMA_MODEL`. Model pada `.env.example` hanya titik awal,
bukan hasil evaluasi final. Ukuran model perlu disesuaikan dengan memori perangkat.

## Menjalankan Aplikasi

### Opsi A — Langsung di host (pengembangan)

Pastikan PostgreSQL dan Ollama berjalan, lalu gunakan terminal terpisah. Setiap perintah dimulai
dari **root repository**.

**Terminal 1 — AI service**

```powershell
cd ai-service
.\.venv\Scripts\python.exe -m uvicorn app.main:app --host 127.0.0.1 --port 8001
```

**Terminal 2 — Backend**

```powershell
cd backend
go run ./cmd
```

**Terminal 3 — Frontend**

```powershell
cd frontend
npm run dev
```

| Layanan | Alamat lokal |
| --- | --- |
| Frontend | `http://localhost:5173` |
| Backend API | `http://localhost:8888/api/v1` |
| AI service health | `http://127.0.0.1:8001/health` |
| AI service API docs | `http://127.0.0.1:8001/docs` |
| Ollama | `http://127.0.0.1:11434` |

Frontend memanggil `VITE_API_URL`, dengan default `http://localhost:8888/api/v1`. Respons
`{"status":"ok"}` dari health AI service hanya menunjukkan proses hidup, bukan kesiapan model.

#### Memastikan instalasi berhasil

1. Buka `http://127.0.0.1:8001/health` dan pastikan hasilnya `{"status":"ok"}`.
2. Buka `http://localhost:5173`, lalu daftar dan login sebagai **System Analyst**.
3. Jalankan satu generate di `/generate`, lalu buka hasilnya di `/review`.
4. Daftar akun kedua sebagai **Quality Assurance**, upload [`golden-dataset.json`](golden-dataset.json)
   di `/evaluation/golden-dataset`, lalu jalankan evaluasi di `/evaluation`.

Pada mode dev, halaman report dapat menampilkan data contoh lewat `/evaluation/reports/demo`.

### Opsi B — Docker Compose

`docker-compose.yml` menjalankan `postgres`, `backend`, `ai-service`, dan `frontend` (nginx).
Ollama **tidak** termasuk; `OLLAMA_URL` harus menunjuk ke Ollama yang dapat dijangkau dari container.

Buat file `.env` di root repository (dibaca Compose untuk substitusi variabel):

```dotenv
DB_USER=postgres
DB_PASS=GANTI_DENGAN_PASSWORD_DATABASE
DB_NAME=story2gherkin_db
JWT_SECRET=GANTI_DENGAN_SECRET_JWT_ACAK
AI_SERVICE_KEY=GANTI_DENGAN_SECRET_INTERNAL_ACAK
OLLAMA_URL=http://host.docker.internal:11434
OLLAMA_MODEL=<nama-model>
```

```powershell
docker compose up -d --build
```

File Compose tidak mempublikasikan port ke host dan tidak meneruskan variabel reset password ke
backend. Untuk pemakaian lokal, buat `docker-compose.override.yml` di root repository (dibaca
otomatis oleh Compose) **sebelum** menjalankan perintah di atas:

```yaml
services:
  frontend:
    ports:
      - "8080:80"
  backend:
    environment:
      # Hanya untuk fitur reset password
      FRONTEND_URL: http://localhost:8080
      SMTP_HOST: ${SMTP_HOST:-}
      SMTP_PORT: ${SMTP_PORT:-587}
      SMTP_AUTH_EMAIL: ${SMTP_AUTH_EMAIL:-}
      SMTP_AUTH_PASSWORD: ${SMTP_AUTH_PASSWORD:-}
```

Isi nilai `SMTP_*` di `.env` root, lalu buka `http://localhost:8080`. Perintah pemeriksaan:

```powershell
docker compose ps
docker compose logs -f backend ai-service
```

- `host.docker.internal` tersedia di Docker Desktop. Di Linux, pakai alamat IP host, dan pastikan
  Ollama menerima koneksi dari luar loopback (mis. `OLLAMA_HOST=0.0.0.0`) di jaringan tepercaya.
- Compose memakai `OLLAMA_NUM_PREDICT=2048` bila variabel itu tidak diisi; `.env.example` AI service memakai `4096`.
- `docker compose down` menghentikan aplikasi tanpa menghapus data. Opsi `-v` juga menghapus database.

Image backend sudah memuat
Chromium untuk fitur end-to-end test.

## API

Semua endpoint backend berada di bawah prefix `/api/v1`. Endpoint selain `/auth/*` membutuhkan
header `Authorization: Bearer <access_token>`. Kolom role menunjukkan role yang diizinkan oleh service.

### Autentikasi

| Metode | Endpoint | Fungsi |
| --- | --- | --- |
| POST | `/auth/register` | Membuat akun (`role`: `qa` atau `system_analyst`) |
| POST | `/auth/login` | Mendapatkan access token dan refresh token |
| POST | `/auth/logout` | Mengembalikan respons sukses (lihat catatan di bawah) |
| POST | `/auth/refresh` | Memperbarui token |
| POST | `/auth/password-reset/send` | Mengirim email reset password |
| POST | `/auth/password-reset/reset` | Mengganti password memakai token reset |

**Logout** tidak mencabut token di server. Frontend bertanggung jawab menghapus token dan state
autentikasi.

### Skenario (System Analyst)

| Metode | Endpoint | Fungsi |
| --- | --- | --- |
| POST | `/scenarios/generate` | Generate skenario dari user story |
| GET | `/scenarios` | Daftar skenario milik pengguna |
| GET | `/scenarios/:id` | Detail skenario beserta hasil validasi |
| PUT | `/scenarios/:id` | Menyimpan koreksi Gherkin |
| GET | `/scenarios/:id/download` | Mengunduh file `.feature` |
| POST | `/scenarios/:id/behat-runs` | Menjalankan end-to-end test di browser headless |
| GET | `/scenarios/:id/behat-runs` | Riwayat end-to-end test (10 terakhir) |
| GET | `/history` | Riwayat generate |
| GET | `/history/:id` | Detail riwayat generate |

<details>
<summary><strong>Contoh request generate</strong></summary>

```json
{
  "user_story": "As a registered user, I want to log in to access my dashboard.",
  "gui_elements": ["Login button", "Password field"],
  "free_scenario": "The user enters a password in the Password field and clicks the Login button. Valid credentials open the dashboard; an incorrect password shows an error."
}
```

Batas input: `user_story` 10–8000 karakter, `gui_elements` 1–30 item (masing-masing ≤ 200
karakter), `free_scenario` 10–4000 karakter.

Respons memuat `scenario_id`, `feature` (`feature_name`, `scenarios[]` dengan `name`, `kind`,
`gui_element_ids`, `given`, `when`, `then`, serta `warnings`), `gherkin`, dan `duration_ms`.
Elemen GUI yang tidak disebut di step dilaporkan pada `warnings`.

</details>

<details>
<summary><strong>Contoh request end-to-end test</strong></summary>

```json
{
  "base_url": "https://app-yang-diuji.example.com",
  "scenario": "Valid login",
  "values": { "email": "qa@example.com", "password": "rahasia" }
}
```

Langkah diambil dari teks Gherkin skenario yang disimpan. `scenario` memilih skenario berdasarkan
nama (kosong berarti skenario pertama), dan `values` mengisi placeholder `<nama>` pada step.
Pola step yang didukung:

| Step | Aksi |
| --- | --- |
| `I open "/login"` | Membuka path pada `base_url` |
| `I fill "Email" with "<email>"` | Mengisi input berdasarkan placeholder, name, id, aria-label, atau label |
| `I press Enter in "Collection Name"` | Memfokuskan input yang dituju dan menekan Enter |
| `I click "Masuk"` | Memilih tombol atau tautan yang terlihat dan aktif berdasarkan teks, nilai tombol input, atau `aria-label` |
| `I select "Female" from "Gender"` | Memilih opsi (berdasarkan teks atau value) pada `<select>` native; mencari select seperti `I fill` |
| `I check "Terms"` / `I uncheck "Newsletter"` | Mencentang atau melepas checkbox/radio, termasuk yang dibungkus `<label>` atau ber-`role="checkbox"` |
| `I see "Dashboard"` | Menunggu teks muncul di halaman |
| `the URL contains "/dashboard"` | Menunggu URL memuat teks tersebut |

Runner mengutamakan kecocokan label penuh. Untuk dua label yang sama, tombol submit
di formulir mendapat prioritas atas tautan navigasi. Jika beberapa elemen masih sama
kuat, langkah berhenti dengan `ERROR` dan pesan `ambiguous click`. Gunakan label yang
lebih spesifik. Hasil klik menampilkan jenis elemen, misalnya `clicked <button>`.
Assertion URL tetap mencocokkan substring lengkap. Pesan hasil menghilangkan informasi
pengguna di URL, query, dan fragmen kompleks. Path dan anchor sederhana tetap terlihat.

Generator mempertahankan urutan siklus `When` dan `Then`, termasuk `When I open` setelah
login. Gunakan teks `gherkin` untuk eksekusi. Array `given`, `when`, dan `then` dalam
respons dipakai untuk pengelompokan dan cakupan elemen. Batas dokumen Review tetap
65.536 karakter. Generator meminta koreksi saat hasil terlalu panjang.

Hanya skenario berstatus valid yang dapat dijalankan. Batas waktu 10 detik per langkah dan
60 detik per run. Langkah setelah kegagalan ditandai `SKIPPED`.

Browser berjalan di server, sehingga `base_url` wajib berupa alamat publik. Alamat privat,
loopback, link-local (termasuk metadata cloud), dan nama service Docker ditolak dengan HTTP 400.
Seluruh koneksi browser, termasuk redirect dan request dari script halaman, melewati proxy yang
memblokir alamat tersebut. `I open "..."` hanya boleh berisi path pada host `base_url` (mis. `/login`).
Untuk pengembangan lokal saja, set `E2E_ALLOW_PRIVATE_TARGETS=true` di `backend/.env` agar
aplikasi di `localhost` dapat diuji; **jangan** aktifkan di server.

</details>

### Golden Dataset dan Evaluasi (QA)

| Metode | Endpoint | Fungsi |
| --- | --- | --- |
| POST | `/golden-datasets` | Upload dataset (multipart: `name`, `description`, `file`) |
| GET | `/golden-datasets` | Daftar dataset |
| GET | `/golden-datasets/:id` | Detail dataset |
| PUT | `/golden-datasets/:id` | Mengubah nama/deskripsi, opsional mengganti file |
| DELETE | `/golden-datasets/:id` | Menghapus dataset |
| POST | `/evaluation-runs` | Memulai Run Evaluation untuk sebuah dataset |
| GET | `/evaluation-runs/:run_id/progress` | Progres run (`QUEUED`, `RUNNING`, `COMPLETED`, `FAILED`) |
| GET | `/evaluation-runs` | Daftar report |
| GET | `/evaluation-runs/:run_id` | Detail report |
| GET | `/evaluation-runs/:run_id/download` | Mengunduh report dalam CSV |
| DELETE | `/evaluation-runs/:run_id` | Menghapus report yang sudah selesai |

Hanya satu Run Evaluation yang dapat aktif pada satu waktu. HTTP 200 pada endpoint progres berarti
status berhasil dibaca; hasil run dibaca dari `data.status`.

<details>
<summary><strong>Format file Golden Dataset</strong></summary>

```json
{
  "items": [
    {
      "item_title": "Successful checkout",
      "user_story_text": "As a customer, I want to complete checkout so that my order can be processed.",
      "gui_elements": ["Cart", "Checkout button", "Shipping Address", "Payment Method", "Confirm button"],
      "free_scenario_text": "The customer opens the cart, enters a shipping address, selects a payment method, and confirms the order.",
      "expected_gherkin": "Feature: Checkout\n  Scenario: Successful order checkout\n    Given ...",
      "acceptance_criteria": [
        "customer clicks the Checkout button",
        "order is recorded"
      ]
    }
  ]
}
```

Template lengkap: [`backend/database/golden_dataset_template.json`](backend/database/golden_dataset_template.json).
Contoh dataset yang lebih besar: [`golden-dataset.json`](golden-dataset.json).

</details>

### API internal — AI service

Dipanggil oleh backend, bukan oleh browser. Semua endpoint selain `/health` membutuhkan
header `X-AI-Service-Key`.

| Metode | Endpoint | Keterangan |
| --- | --- | --- |
| GET | `/health` | Liveness |
| POST | `/internal/scenarios/generate` | Generate via LLM; 503 bila generator sibuk/model tidak tersedia, 504 bila timeout, 502 bila output model tidak valid |
| POST | `/internal/scenarios/generate-rule-based` | Generate baseline rule-based (tanpa LLM) |
| POST | `/internal/scenarios/validate` | Validasi Gherkin dan hitung cakupan elemen GUI |

Body generate sama dengan kontrak backend (`user_story`, `gui_elements`, `free_scenario`).
Validator hanya mendukung keyword `Feature`, `Scenario`, `Given`, `When`, `Then`, `And`;
`Background`, `Rule`, dan `Scenario Outline` belum didukung.

## Pengujian

### Backend (Go)

Dari folder `backend`:

```powershell
go vet ./...
go test ./...
go test ./test/bdd -count=1 -v
```

- BDD memakai Godog dengan file `.feature` di `backend/test/bdd/features`.
- Tes integrasi PostgreSQL (mis. `test/scenario/evaluation_report`) hanya berjalan bila
  `TEST_DATABASE_URL` diisi dan dilewati bila tidak. Helper hanya menerima database bernama
  `story2gherkin_test` atau `story2gherkin_migration_test`:

```powershell
$env:TEST_DATABASE_URL = "postgres://user:pass@localhost:5432/story2gherkin_test?sslmode=disable"
go test -count=1 -v ./test/scenario/evaluation_report
```

### AI service (Python)

Dari folder `ai-service`:

```powershell
# Seluruh unit test (config, schema, prompt, generator, client LLM, rule-based, validator)
.\.venv\Scripts\python.exe -m pytest tests/unit -v

# Suite yang dijalankan CI
.\.venv\Scripts\python.exe -m pytest tests/unit/test_review_validation.py tests/api/test_review_api.py --noconftest -q -o addopts=
```

`tests/unit/test_llm_client.py::test_openrouter_sends_api_key` ditandai `xfail` karena
`OpenRouterClient` belum mengirim header `Authorization`. Hapus marker tersebut setelah bug
diperbaiki; tes akan gagal sebagai pengingat bila bug sudah diperbaiki tetapi marker masih ada.

> **Catatan:** `tests/api/test_api.py` dan `tests/bdd` masih memakai fixture kontrak lama
> (`acceptance_criteria`, output JSON) di `tests/support.py`, sehingga sebagian besar tesnya
> gagal. Keduanya perlu diperbarui sebelum seluruh suite dan laporan coverage dapat dijalankan.

Tes memakai HTTP mock dan memblokir koneksi jaringan nyata, sehingga tidak memerlukan GPU
atau provider berbayar. Hasil PASS tidak menggantikan review kualitas output model.

### Frontend

Dari folder `frontend`:

```powershell
npm run lint
npm run build
```

Belum ada suite unit test UI maupun script `test` di `package.json`.

## CI/CD

- **CI** ([`.github/workflows/ci.yml`](.github/workflows/ci.yml)) berjalan pada pull request ke
  `develop`, `main`, dan `feat/evaluation`, serta push ke `develop` dan `main`:
  - backend: `go vet`, `go test -race` dengan PostgreSQL service (`TEST_DATABASE_URL` tersedia), `go build`;
  - frontend: `npm ci`, `npm run lint`, `npm run build`;
  - AI service: tes validator review (lihat perintah di atas).
- **CD** ([`.github/workflows/cd.yml`](.github/workflows/cd.yml)) memicu deployment Coolify setelah
  CI sukses pada push ke `main`, selama `main` belum bergerak ke commit lain.

## Kontribusi Tim

1. Ambil pekerjaan dari GitHub Issues dan sepakati acceptance criteria.
2. Pastikan pekerjaan lokal sudah tersimpan, lalu perbarui `develop`.
3. Buat branch fitur dari `develop` terbaru.
4. Kerjakan perubahan dan jalankan test yang relevan.
5. Buat Pull Request ke `develop` dan minta review anggota tim.
6. Gabungkan `develop` ke `main` setelah target sprint dan validasi tim terpenuhi; push ke `main` memicu deployment.

```powershell
git switch develop
git pull --ff-only origin develop
git switch -c feat/nama-fitur
```

Gunakan template Feature melalui **Issues → New issue** (`.github/ISSUE_TEMPLATE/`). Cantumkan
issue terkait pada Pull Request. `.env`, virtual environment, token, dan log tidak ikut di-push.

## Kendala Umum

| Pesan atau kondisi | Pemeriksaan |
| --- | --- |
| `open .env: ... file specified` | Pastikan `backend/.env` ada dan jalankan Go dari folder `backend`. |
| `password authentication failed` | Cocokkan username/password PostgreSQL dengan environment. |
| `database does not exist` | Buat database pada server PostgreSQL yang digunakan aplikasi. |
| `uuid_generate_v4() does not exist` | Akun database tidak dapat membuat extension; aktifkan `uuid-ossp` secara manual. |
| `Set AI_SERVICE_KEY to a random secret...` | Isi `AI_SERVICE_KEY` minimal 32 karakter di `ai-service/.env`. |
| `Set OLLAMA_MODEL...` | Isi `OLLAMA_MODEL` sesuai `ollama list`. |
| `cannot find main module` | Jalankan perintah Go dari folder yang berisi `go.mod`. |
| `ollama is not recognized` | Install Ollama dan buka ulang terminal/VS Code. |
| `attempted relative import` | Jalankan `python -m uvicorn app.main:app` dari folder `ai-service`. |
| Email reset password tidak terkirim | Isi `FRONTEND_URL` dan seluruh `SMTP_*`; untuk Gmail gunakan App Password. |
| HTTP 401 dari backend | Periksa access token dan header Bearer. |
| HTTP 403 dari backend | Role akun tidak sesuai fitur (System Analyst vs QA). |
| HTTP 401 dari AI service | `AI_SERVICE_KEY` backend dan AI service berbeda. |
| HTTP 502 saat generate | Output model tidak lolos parser/validasi; coba lagi atau ganti model. |
| HTTP 503 saat generate | Generator sedang memproses permintaan lain, atau Ollama/model tidak tersedia. |
| HTTP 504 saat generate | Inferensi melebihi `LLM_TIMEOUT_SECONDS`; sesuaikan timeout atau ukuran model. |
| End-to-end test berstatus `ERROR` | Chrome/Chromium tidak ditemukan oleh backend, atau `base_url` tidak dapat dijangkau dari backend. |
| Run Evaluation ditolak | Run lain masih aktif, atau dataset tidak memiliki item. |
| `no Go files` pada folder test | Pastikan file tersimpan sebagai `*_test.go`. |

## Dokumentasi Lain

| Dokumen | Isi |
| --- | --- |
| [`ai-service/README.md`](ai-service/README.md) | Menjalankan AI service dengan Ollama |
| [`ai-service/README_OPENROUTER.md`](ai-service/README_OPENROUTER.md) | Konfigurasi OpenRouter |
| [`docs/RUN_EVALUATION_ANALYSIS.md`](docs/RUN_EVALUATION_ANALYSIS.md) | Analisis dan perbaikan Run Evaluation, serta risiko lanjutan |
| [`docs/EVALUATION_REPORT_API.md`](docs/EVALUATION_REPORT_API.md) | Kontrak API Evaluation Report |
| [`docs/REVIEW_SCENARIO.md`](docs/REVIEW_SCENARIO.md), [`docs/REVIEW_BDD.md`](docs/REVIEW_BDD.md) | Fitur review skenario |
| [`docs/GOLDEN_DATASET_BDD.md`](docs/GOLDEN_DATASET_BDD.md) | BDD Golden Dataset |
| [`docs/ROLE_NAVIGATION.md`](docs/ROLE_NAVIGATION.md) | Navigasi berdasarkan role |
| [`docs/DOCUMENTATION.md`](docs/DOCUMENTATION.md) | Dokumentasi umum proyek |

## Referensi

- [Gin](https://gin-gonic.com/docs/)
- [GORM](https://gorm.io/docs/)
- [FastAPI](https://fastapi.tiangolo.com/)
- [Ollama](https://docs.ollama.com/)
- [OpenRouter](https://openrouter.ai/docs)
- [Gherkin](https://cucumber.io/docs/gherkin/)
- [chromedp](https://github.com/chromedp/chromedp)
- [Godog](https://github.com/cucumber/godog)
- [pytest-bdd](https://pytest-bdd.readthedocs.io/en/stable/)
