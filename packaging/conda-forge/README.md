# Рецепт `conda-forge` для `ruspell`

Эта папка содержит готовый шаблон рецепта формата `rattler-build` (`recipe.yaml`, `schema_version: 1`) для публикации библиотеки **`ruspell`** (часть открытой экосистемы [rulemma.ru](https://rulemma.ru/)) в канал [`conda-forge`](https://conda-forge.org/) (`conda install -c conda-forge ruspell` / `mamba install -c conda-forge ruspell` / `pixi add ruspell`). Исходный пакет публикуется на [PyPI (`ruspell`)](https://pypi.org/project/ruspell/) и [GitHub (`DimaKorshikov/ruspeller`)](https://github.com/DimaKorshikov/ruspeller).

## Как подать PR в `conda-forge/staged-recipes`

1. После выхода релиза `vX.Y.Z` на PyPI получите SHA-256 архива `ruspell-X.Y.Z.tar.gz`:

```bash
curl -sL "https://pypi.org/pypi/ruspell/0.5.6/json" \
  | python3 -c "import json,sys; d=json.load(sys.stdin); print([u['digests']['sha256'] for u in d['urls'] if u['packagetype']=='sdist'][0])"
```

2. Подставьте полученный `sha256` и актуальную `version` в `recipe.yaml`.
3. Сделайте форк [`conda-forge/staged-recipes`](https://github.com/conda-forge/staged-recipes), скопируйте `recipe.yaml` в `recipes/ruspell/recipe.yaml` и откройте Pull Request.
4. После зелёных сборок CI (`linux-64`, `linux-aarch64`, `osx-arm64`, `osx-64`, `win-64`) и ревью сопровождающих `conda-forge` создаст отдельный репозиторий `conda-forge/ruspell-feedstock`, который дальше будет обновляться автоматически ботом `regro-cf-autotick-bot` при каждом новом релизе на PyPI.

## Особенности сборки

- Нативная разделяемая библиотека (`libruspell.so` / `libruspell.dylib` / `ruspell.dll`) компилируется из исходников Go (`./capi`) с `CGO_ENABLED=1` компилятором `go-cgo` без сторонних Go-модулей (`stdlib`).
- На Windows библиотека собирается через `m2w64_c` + `go-cgo` со статической линковкой `libgcc` и нативным Win32 FLS (без зависимости от `libwinpthread-1.dll`).
- Открытая 4-слойная модель (`model/*.gz`, `model/manifest.json`, `model/LICENSE`) и лицензионные файлы (`LICENSE`, `THIRD_PARTY_LICENSES`) упаковываются ровно в одной копии автоматически через `setup.py`.
