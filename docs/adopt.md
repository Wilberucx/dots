# Comando `adopt`

Importa uno o más archivos o árboles de configuración existentes al repositorio
de dots y los registra en el `dots.lua` del módulo. Está pensado para adoptar
configuraciones reales en una sola pasada, sin preguntas cuando usás `--yes`.

`adopt` siempre escribe **Lua** (`dots.lua`). Si un módulo todavía usa el
`path.yaml` legacy, el comando se detiene y pide migrarlo primero:

```bash
dots migrate -m MiModulo
```

## Uso

```bash
dots adopt [flags] <ruta> [ruta...]
```

| Flag | Descripción |
|---|---|
| `-m, --module <nombre>` | Módulo destino. Se crea si no existe. |
| `--as <ruta>` | Ruta relativa dentro del módulo (solo con una única ruta). |
| `--to` | Fuerza `dir():to()` para los directorios. |
| `--into` | Fuerza `dir():into()` para los directorios. |
| `-e, --exclude <glob>` | Patrón a excluir. Repetible. |
| `--ignore <patrón>` | Patrón que excluye de esta corrida y se agrega al `.gitignore` del repo. Repetible. |
| `-y, --yes` | No interactivo: nunca pregunta. |
| `--dry-run` | Muestra el plan sin tocar nada. |
| `-n, --name <nombre>` | Alias deprecado de `--module`. |

`--to` y `--into` son mutuamente excluyentes. `--as` solo aplica a una ruta.

## Ejemplos

```bash
# Un archivo suelto
dots adopt -m Zsh ~/.zshrc

# Un árbol completo, sin prompts (probá primero con --dry-run)
dots adopt -m herdr-app -y --dry-run ~/.config/herdr-app \
  --exclude 'mods/picker' \
  --exclude 'installed.json' \
  --exclude 'data' \
  --ignore '/herdr-app/mods/*/gpui-kit.d.ts' \
  --ignore '/herdr-app/mods/*/jsconfig.json'
dots adopt -m herdr-app -y ~/.config/herdr-app \
  --exclude 'mods/picker' \
  --exclude 'installed.json' \
  --exclude 'data' \
  --ignore '/herdr-app/mods/*/gpui-kit.d.ts' \
  --ignore '/herdr-app/mods/*/jsconfig.json'

# Forzar que un directorio se enlace entero
dots adopt -m Alacritty --to ~/.config/alacritty

# Ubicar algo con un nombre distinto dentro del módulo
dots adopt -m App --as config/custom.conf ~/.config/app/custom.conf
```

## Cómo se expande un árbol

Cuando la ruta es un directorio, `adopt` lo recorre y genera una entrada por
unidad:

- Los archivos sueltos se convierten en `file("ruta", "~/.destino")`.
- Un directorio cuyos hijos son todos directorios se trata como **contenedor**:
  cada hijo es una unidad.
- Un directorio unidad se emite como `dir("ruta"):to(...)` o
  `dir("ruta"):into(...)`.
- Los archivos y directorios excluidos se omiten.

El repositorio se usa como raíz relativa del módulo, de modo que adoptar
`~/.config/herdr-app` con `-m herdr-app` produce rutas como
`mods/leader`, `layouts/agents-first.json`, etc.

## Estrategia `to` vs `into`

La estrategia se decide automáticamente y se explica en la salida del plan:

1. **`dir():to()`** — el directorio es autocontenido y se enlaza entero. También
   se elige cuando algún archivo JS/TS del directorio importa un hermano
   (`import "./agents.js"`): algunos hosts rechazan imports relativos a través
   de symlinks, así que el directorio debe ser real.
2. **`dir():into()`** — el destino también contiene archivos que la aplicación
   genera en runtime (por ejemplo `gpui-kit.d.ts`, `jsconfig.json`, backups).
   Solo se mueven y enlazan los hijos autorados; los generados se quedan en su
   lugar.

Ejemplo de la salida del plan:

```
• dir("mods/leader"):into("~/.config/herdr-app/mods/leader")  (destination holds runtime/generated files; link authored children only)
• dir("mods/side-stack"):to("~/.config/herdr-app/mods/side-stack")  (relative sibling import requires a real directory)
```

Usá `--to` o `--into` para forzar el criterio cuando la heurística no alcance.

## Exclusiones

Se aplican, en este orden:

1. Patrones por defecto: `*.orig`, `*.bak`, `*.bak-*`, `.git`.
2. Patrones de `--exclude` y `--ignore`, comparados contra la ruta relativa, el
   nombre base y la ruta dentro del módulo.
3. Patrones del `.gitignore` del repositorio.
4. Patrones de `.dotsignore` en la raíz del repo y en el directorio del módulo
   (misma sintaxis que `.gitignore`; los del módulo son relativos al módulo).

`.dotsignore` es la forma genérica de dejar fuera lo que la aplicación instala
o genera sin hardcodear nombres en `dots`:

```gitignore
# <repo>/.dotsignore
/herdr-app/mods/agents
/herdr-app/mods/picker
/herdr-app/installed.json
```

`--ignore` además agrega los patrones al `.gitignore` del repo de forma
idempotente, y los aplica a la corrida actual.

## Modelo de seguridad

El diseño sigue los patrones que usan Stow, chezmoi y dotbot para no perder
datos:

- **Plan primero, conflicto antes de mutar**: se valida todo el plan; si un
  destino ya tiene contenido distinto, `adopt` aborta sin mover nada.
- **Nunca pisa el repo**: si el archivo ya existe en el repositorio con contenido
  distinto, se detiene en lugar de sobrescribirlo.
- **Backups `.orig`**: si hay que reemplazar un destino real por un symlink, se
  guarda `archivo.orig` (o `.orig.N`).
- **Escrituras atómicas**: `dots.lua` y `.gitignore` se escriben a un temporal y
  se renombran.
- **Lock de ejecución**: solo una adopción a la vez por repo
  (`.dots-adopt.lock`); un lock viejo (10 min) se recupera solo.
- **Límites del árbol**: no se siguen symlinks que salgan del árbol adoptado y
  nunca se adopta el repo, algo dentro de él, ni un padre que lo contenga.
- **Módulos protegidos**: no se reutiliza un directorio existente que no sea un
  módulo; se pide otro `-m`.
- **Idempotente**: las entradas ya declaradas no se duplican.

## Inspiración en otras herramientas

| Herramienta | Patrón que retomamos |
|---|---|
| GNU Stow | `.stow-local-ignore` → `.dotsignore`; `--adopt` mueve y enlaza |
| chezmoi | plan explícito, nunca sobrescribir silenciosamente, estado idempotente |
| dotbot | directivas declarativas (`link`/`create`) y ejecución desde un plan |
| rcm / yadm | respaldo del original antes de reemplazar |

## Qué hace internamente

1. Valida cada ruta. Si está fuera de `$HOME` pide confirmación; con `--yes`
   falla con un error claro en lugar de preguntar.
2. Determina el módulo y la raíz de destino (a partir de las entradas ya
   existentes en `dots.lua`, o de la propia ruta adoptada).
3. Construye un plan de entradas y detecta la estrategia de cada directorio.
4. Mueve los archivos autorados al repo y crea los symlinks, de forma
   transaccional (rollback ante cualquier error).
5. Si hay que reemplazar un archivo existente por un symlink, lo respalda como
   `<archivo>.orig` (o `.orig.N` si ya existía).
6. Agrega a `dots.lua` solo las entradas que faltan: reejecutar `adopt` es
   idempotente y nunca pisa entradas ni contenido existentes.
7. Opcionalmente agrega los patrones de `--ignore` al `.gitignore`.

## Adoptar algo ya enlazado al repo

Si la ruta ya es un symlink que apunta al repositorio, `adopt` no mueve nada:
solo asegura que la entrada exista en `dots.lua`. Esto permite reejecutar el
comando sobre un módulo ya adoptado sin efectos.

## Errores comunes

- **Ruta inexistente**: el archivo o directorio debe existir antes de adoptar.
- **Módulo legacy con `path.yaml`**: ejecutá `dots migrate -m <módulo>` primero.
- **Ya existe en el repo con contenido distinto**: `adopt` no sobrescribe.
  Revisá el archivo o adoptá con `--as` en otra ruta.
- **Fuera de `$HOME` con `--yes`**: volvé a ejecutar sin `--yes` para confirmar.
