# Ajan sürtünme notları

- CSS katmanları: liquid-glass kit'i çalışırken `@layer components` stilini `<head>`in başına koyar ve katman sırasını bozar; kendi stillerimiz bu yüzden `app` katmanında (`web/src/styles/app.css`).
- `list-item`, `ring` gibi sınıf adları Tailwind yardımcılarıyla çakışır; `@source not inline(...)` ile kapatılır ya da ad değiştirilir.
- Giriş animasyonlarında `both` kullanma: bittikten sonra da `position: fixed` çocukların çerçevesi olur (telefon sayfası yanlış yerde açılmıştı). `backwards` yeter.
- SQLite'ta okuyup sonra yazan işlemler `db.WriteTx` kullanmalı; düz `Tx` araya başka bir yazma girince beklemeden "database is locked" döner.
- Testte canlı akış açık bir sayfada `networkidle` hiç gelmez; belirli bir öğeyi bekle.
- Mac'te komutlar `ssh mac 'zsh -lc "…"'` ile çalışır; yoksa `go` ve `npx` PATH'te olmaz.
