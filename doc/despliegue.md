# Despliegue en la VM de test y de producción

Un comando despliega el plano de control de ForgeArrAI (`cmd/server` más `web/dist`, junto con el binario del runner que el servidor ofrece) en una VM persistente, de test o de producción (`--env test|prod`):

```sh
scripts/deploy/deploy.sh --env test
```

Esta guía explica cómo preparar la VM una sola vez, cómo se autentica el despliegue, cómo usarlo, cómo acceder al servicio, cómo volver atrás y cómo restaurar la base de datos. No hace falta leer los scripts para seguirla. Los scripts viven en `scripts/deploy/`; sus cabeceras repiten lo esencial.

Los valores de ejemplo (`<host>`, `<usuario>`, `<root>`) son marcadores: sustitúyelos por los de tu VM. Ningún host, usuario ni secreto real aparece en el repositorio.

## Requisitos

En la máquina desde la que despliegas:

- `bash`, `ssh`, `ssh-add` y `scp`. `rsync` es opcional: si falta, se copia con `scp`.
- `go` y `npm`, porque el despliegue ejecuta los tests y construye el paquete (`go build` y `vite build`). Si `web/node_modules` no tiene `vue`, ejecuta `npm ci`.

En la VM:

- Debian o Ubuntu (el aprovisionamiento usa `apt-get`), con systemd y `flock` (paquete `util-linux`, presente por defecto).
- Arquitectura `x86_64` o `aarch64`.
- Un usuario con acceso SSH por clave y `sudo` sin contraseña (`NOPASSWD`). `deploy.sh` comprueba ambas cosas antes de nada.
- El aprovisionamiento instala el paquete `postgresql` de la distribución, que debe ser la 14 o posterior.

## Preparación única

### 1. Configuración local

Copia la plantilla y rellena lo obligatorio:

```sh
cp scripts/deploy/test.env.example scripts/deploy/test.env   # ignorado por git
cp scripts/deploy/prod.env.example scripts/deploy/prod.env   # solo si despliegas en producción
```

En `scripts/deploy/<env>.env` (o exportado en el shell, que tiene prioridad):

```sh
DEPLOY_HOST=<host>      # nombre, IP o alias de ~/.ssh/config
DEPLOY_USER=<usuario>   # con sudo sin contraseña
```

El resto de variables tiene valores por defecto (ver [Variables](#variables)). El archivo se lee como texto: no se ejecuta, así que no lo uses para claves privadas ni tokens.

### 2. Autenticación SSH

Ver [Autenticación](#autenticación). Antes de seguir, comprueba que el acceso funciona:

```sh
ssh <usuario>@<host> true
```

### 3. Aprovisionamiento con `--bootstrap`

```sh
scripts/deploy/deploy.sh --bootstrap --env test
```

Copia `remote/bootstrap.sh`, `remote/env.template` y `remote/forgearrai.service` a la VM y ejecuta el aprovisionamiento como root. No ejecuta tests, no construye ni instala nada. Al final imprime `The VM is ready`.

El aprovisionamiento es idempotente: crea solo lo que falta. Deja en la VM:

- el usuario de sistema `forgearrai`;
- el rol y la base de datos PostgreSQL `forgearrai`, con una contraseña generada;
- `<root>/releases/` y `<root>/shared/`;
- `<root>/shared/environment`, el marcador del entorno (`test` o `prod`; modo 644, propietario root);
- `<root>/shared/.env`, con la URL de la base de datos, los tokens y la URL pública (modo 600, propietario `forgearrai`). Si el archivo ya existe, **no se toca**, ni siquiera para cambiar `DEPLOY_PUBLIC_URL`;
- la unidad `forgearrai.service`, habilitada pero no arrancada. La arranca `install.sh` en el primer despliegue.

### 4. Pasos manuales: puerto y cortafuegos

El aprovisionamiento no configura cortafuegos ni TLS. Hay que decidir dos cosas:

- **Puerto.** El servidor escucha en `:<SERVER_API_PORT>` de `<root>/shared/.env`, es decir, en **todas las interfaces**. Por defecto es `28100`. `DEPLOY_APP_PORT` debe coincidir con ese valor; si no, la URL y el túnel que imprime el despliegue apuntan a otro puerto.
- **Cortafuegos.** Si quieres llegar por red, abre ese puerto TCP solo a los orígenes que necesites, por ejemplo con `sudo ufw allow from <ip-permitida> to any port <puerto> proto tcp`. Si no lo abres, usa el túnel de la sección de acceso: no hace falta ningún puerto público.

Si accedes por otra URL (un proxy con TLS, por ejemplo), define `DEPLOY_PUBLIC_URL` antes del `--bootstrap`. Como `shared/.env` no se sobrescribe, si ya existía hay que editar `FORGE_PUBLIC_URL` a mano y reiniciar el servicio.

## Entornos: test y prod

`--env test|prod` es obligatorio. Cada entorno tiene su fichero (`scripts/deploy/test.env`, `scripts/deploy/prod.env`; plantillas `*.env.example`), así que configurar uno no obliga a tocar el otro. Las variables exportadas en el shell siguen teniendo prioridad sobre el fichero, en ambos.

Antes de cualquier cambio, `deploy.sh` imprime el destino: entorno, `usuario@host:puerto`, raíz, URL y acción.

- **Confirmación en prod.** En un terminal pregunta y hay que escribir el host (`DEPLOY_HOST`). Sin terminal exige `--confirm <host>` con exactamente `DEPLOY_HOST`. Si falta o no coincide, termina sin tocar nada. `test` nunca pregunta.
- **Marcador de la VM.** `--bootstrap --env X` escribe `<root>/shared/environment` (idempotente). Tras comprobar el acceso, `deploy.sh` lo lee y se niega si no coincide con `--env`. Si la raíz existe y no tiene marcador (una VM anterior a esto), pide `--bootstrap --env X`. Un `--bootstrap` tampoco cambia el marcador de una VM de otro entorno: si estuviera mal, se corrige a mano en la VM.

### Migración desde `scripts/testvm`

El despliegue de test estaba antes en `scripts/testvm/` con `scripts/testvm/.env` y `TESTVM_*`. Para conservar esa configuración:

```sh
sed 's/^TESTVM_/DEPLOY_/' scripts/testvm/.env > scripts/deploy/test.env
rm scripts/testvm/.env
```

Comprueba que `DEPLOY_HOST` y `DEPLOY_USER` están en `scripts/deploy/test.env`. `scripts/testvm/` ya no existe y `doc/despliegue_vm_test.md` pasó a esta guía.

## Autenticación

El despliegue usa SSH con `BatchMode`: nunca pide contraseña ni passphrase. Elige una de estas dos formas:

| Forma | Variable | Qué hace |
|---|---|---|
| Agente reenviado (por defecto) | ninguna | Ofrece las identidades de `ssh-agent`, que se reenvía a la VM (`ssh -A`). `ssh-add -l` debe listar la clave. |
| Solo una identidad del agente | `DEPLOY_SSH_PUBKEY` | Ruta de la **clave pública**. Solo se ofrece esa identidad del agente; la clave privada no hace falta en esta máquina. |
| Archivo de clave | `DEPLOY_SSH_KEY` | Ruta de la **clave privada**; se pasa a `ssh -i`. Si tiene passphrase, debe estar cargada en el agente. |

Usa como máximo una de las dos variables (`DEPLOY_SSH_KEY` y `DEPLOY_SSH_PUBKEY` no pueden convivir). Si el agente está en un contenedor de desarrollo, comprueba que se reenvía: `ssh-add -l` tiene que listar la clave antes de desplegar.

Los secretos del servicio (tokens y contraseña de la base de datos) no pasan por esta configuración: los genera el aprovisionamiento en la VM.

## Uso

```sh
scripts/deploy/deploy.sh --env test|prod [opciones]
```

Flujo completo, sin opciones:

1. Comprueba la configuración local y el acceso a la VM (SSH, `sudo -n`, arquitectura).
2. Ejecuta los tests (`scripts/deploy/run-tests.sh`). Si fallan, no se construye ni se despliega nada.
3. Construye el paquete `dist/forgearrai-<versión>.tar.gz` (`scripts/deploy/build-package.sh`), con el servidor, la web y el [runner](#runner-del-paquete).
4. Copia el paquete y `remote/install.sh` a un directorio temporal de la VM.
5. Instala la versión y comprueba que arranca (ver [Estructura](#estructura-en-la-vm)).
6. Imprime la versión, la URL y el comando del túnel. El directorio temporal se borra siempre.

La versión tiene la forma `MAJOR.MINOR.YYYYMMDD[-SNAPSHOT]+<sha8>`: la fecha es la del commit de HEAD y `-SNAPSHOT` aparece si el árbol tiene cambios sin confirmar.

### Protecciones de producción

Con `--env prod`:

- `--restore-db`, `--skip-tests`, `--skip-build` y `--tarball` (sin `--rollback`) terminan con código 2 antes de conectar.
- Antes de los tests, la rama debe ser `main`, `git status --porcelain` debe estar vacío y la versión no puede llevar `-SNAPSHOT`.
- Los tests se ejecutan siempre con `run-tests.sh --require-db`: falla si falta `DATABASE_URL`, si es igual a `FORGEARRAI_DATABASE_URL`, si su host es `DEPLOY_HOST` o si `go test -v ./...` imprime «DATABASE_URL not set» (tests de base de datos omitidos).
- Si algún test falla, no se construye ni se despliega.

### Bloqueo contra despliegues simultáneos

Dos despliegues a la vez sobre la misma VM se pisarían, vengan de la misma máquina o de otra. Por eso `deploy.sh` toma un bloqueo en la VM justo después de comprobar el acceso y antes de cualquier otra cosa (comprobación del marcador, `--bootstrap`, tests, copia, `--restore-db`, `--rollback` e instalación):

- Abre una sesión SSH que ejecuta `sudo flock -n /run/lock/forgearrai-deploy.lock` y la mantiene abierta hasta el final. En esa sesión escribe quién tiene el bloqueo en `/run/lock/forgearrai-deploy.info` (usuario, máquina, pid, entorno, acción y hora UTC).
- Si el bloqueo ya está tomado, termina enseguida con código 1, sin copiar ni modificar nada, y muestra ese contenido.
- Se libera solo cuando el despliegue termina, falla, se interrumpe (Ctrl-C, `SIGTERM`), se mata con `kill -9` o se corta la conexión: la sesión se cierra y `flock` suelta el bloqueo. Con un corte de red sin cierre, la VM lo libera cuando `sshd` detecta que la conexión ha muerto (el cliente envía un keep-alive cada 15 s; la espera depende de `ClientAliveInterval` y de los tiempos de TCP de la VM).
- El bloqueo cubre los **tests y la construcción** locales, que pueden tardar: mientras tanto, otro despliegue sobre la misma VM falla. `DEPLOY_LOCK_TIMEOUT` (30 s por defecto) es lo que espera la confirmación de la VM, no el bloqueo ajeno: un bloqueo ocupado falla al momento.
- `/run/lock` es temporal: no sobrevive a un reinicio de la VM, y entonces tampoco hay bloqueo que liberar. `flock` viene en `util-linux`; `--bootstrap` comprueba que está.
- `.info` no se borra al liberar: solo se lee cuando el bloqueo está ocupado, y quien lo toma lo reescribe.
- No hay bloqueo entre VMs distintas: cada VM tiene el suyo.

### Opciones

| Opción | Efecto |
|---|---|
| `--env test\|prod` | Obligatoria. Elige el entorno y su fichero de configuración. Sin ella, sale con código 2. |
| `--confirm <host>` | En `prod`, confirma el despliegue sin terminal; debe ser exactamente `DEPLOY_HOST`. |
| `--skip-tests` | No ejecuta los tests. No válida en `prod`. |
| `--skip-build` | Despliega el paquete más reciente de `dist/`. Tampoco ejecuta tests. No válida en `prod`. |
| `--tarball <fichero>` | Despliega ese paquete. Implica `--skip-build`. En `prod` no vale: allí un paquete ya construido solo entra con `--rollback`. |
| `--rollback <fichero>` | Instala un paquete ya construido para volver a una versión anterior (`test` y `prod`). Muestra `version` y `commit` de su `VERSION.txt` antes de confirmar. No ejecuta tests ni comprueba rama o árbol, y **no toca la base de datos ni las migraciones**: una versión antigua puede no funcionar con una base ya migrada. No es compatible con `--skip-tests`, `--skip-build`, `--tarball`, `--restore-db` ni `--bootstrap`. El paquete debe llevar el [runner](#runner-del-paquete). |
| `--bootstrap` | Solo prepara la VM (ver [Preparación única](#3-aprovisionamiento-con---bootstrap)). No es compatible con `--restore-db`. |
| `--restore-db` | Sustituye la base de datos por el volcado de `DEPLOY_DB_DUMP` antes de instalar. Ver [Restauración](#restauración-de-la-base-de-datos---restore-db). |
| `--backup-db` | Copia la base de datos en la VM (`<root>/backups/predeploy-<UTC>-<anterior>-to-<nueva>.dump`, carpeta 700, fichero 600) con el servicio parado y antes de cambiar `current`; `pg_restore --list` debe poder leerla. Si la copia falla no se instala nada y el servicio se arranca de nuevo. Sin el flag no se copia nada y el despliegue avisa. No es compatible con `--bootstrap` ni con `--restore-db` (este ya guarda una copia de la base que sustituye). El paquete incluye `scripts/restore-db.sh`, `backup-db.sh` y `db-lib.sh`. |
| `-h`, `--help` | Muestra la ayuda. |

Ejemplos:

```sh
scripts/deploy/deploy.sh --env test                          # tests, build e instalación
scripts/deploy/deploy.sh --env test --skip-tests             # build e instalación
scripts/deploy/deploy.sh --env test --skip-build             # reinstala el último paquete de dist/
scripts/deploy/deploy.sh --env test --tarball /ruta/forgearrai-x.tar.gz
scripts/deploy/deploy.sh --env test --backup-db              # copia la base antes de instalar
scripts/deploy/deploy.sh --env prod --confirm <host>         # desde main limpio, con tests con base de datos
scripts/deploy/deploy.sh --env prod --rollback <ruta>/forgearrai-<versión-anterior>.tar.gz --confirm <host>
```

El código de salida es `0` si todo sale bien, `2` si los argumentos son incorrectos y `1` en cualquier otro fallo.

### Variables

Se leen del entorno o de `scripts/deploy/<env>.env`.

| Variable | Obligatoria | Por defecto | Significado |
|---|---|---|---|
| `DEPLOY_HOST` | sí | | Nombre, IP o alias SSH de la VM. Sin usuario, puerto ni corchetes. |
| `DEPLOY_USER` | sí | | Usuario SSH, con `sudo` sin contraseña. |
| `DEPLOY_PORT` | no | `22` | Puerto SSH. |
| `DEPLOY_SSH_KEY` | no | | Ruta de la clave privada (`~/` admitido). Excluyente con `DEPLOY_SSH_PUBKEY`. |
| `DEPLOY_SSH_PUBKEY` | no | | Ruta de la clave pública de la identidad del agente a usar (`~/` admitido). |
| `DEPLOY_ROOT` | no | `/opt/forgearrai` | Raíz del despliegue en la VM. Absoluta, con letras, dígitos y `._+-/`. |
| `DEPLOY_APP_PORT` | no | `28100` | Puerto HTTP del servidor. Debe coincidir con `SERVER_API_PORT` de `shared/.env`. |
| `DEPLOY_PUBLIC_URL` | no | `http://<host>:<DEPLOY_APP_PORT>` | URL externa de la VM. El aprovisionamiento la escribe en `FORGE_PUBLIC_URL` al crear `shared/.env`. |
| `DEPLOY_DB_DUMP` | sí, con `--restore-db` | | Ruta absoluta **en la VM** de un volcado ya subido (`pg_dump -Fc` o `-Ft`). El despliegue no lo sube ni lo borra. |
| `DEPLOY_DB_LOCALE` | no | | Locale de la base nueva, solo si el volcado no lo indica. Debe existir en la VM (p. ej. `en_US.UTF-8`). |
| `DEPLOY_LOCK_TIMEOUT` | no | `30` | Segundos que se espera la confirmación del bloqueo de la VM (ver [Bloqueo](#bloqueo-contra-despliegues-simultáneos)). |

## Estructura en la VM

```
<root>/                     DEPLOY_ROOT, por defecto /opt/forgearrai
├── releases/
│   └── <versión>/          bin/server, bin/runner-linux-amd64 (y .sha256), web/dist, VERSION.txt, doc/, scripts/
├── current -> releases/<versión>
├── shared/
│   └── .env                configuración y secretos, modo 600, propietario forgearrai
└── backups/                solo existe tras --restore-db (directorio 700)
```

- Cada despliegue instala su versión en `releases/<versión>/`. Un despliegue de la misma versión reemplaza esa carpeta.
- `current` es un enlace simbólico que se cambia con un `rename` atómico. Siempre apunta a una release.
- `shared/.env` no forma parte de las releases: sobrevive a los despliegues.
- La unidad es `/etc/systemd/system/forgearrai.service`. Ejecuta `<root>/current/bin/server --web-dir <root>/current/web/dist` con `EnvironmentFile=<root>/shared/.env`.

## Acceso

Tras un despliegue correcto, la salida incluye la URL y el túnel. Hay dos formas de llegar al servicio:

**Túnel SSH (recomendado; no necesita abrir ningún puerto).** Ejecuta en tu máquina el comando que imprime el despliegue, que tiene esta forma:

```sh
ssh -N -L <puerto>:127.0.0.1:<puerto> -p <puerto-ssh> <usuario>@<host>
```

y abre `http://127.0.0.1:<puerto>`.

**Directo.** Abre `DEPLOY_PUBLIC_URL` en el navegador, siempre que el cortafuegos permita el puerto (ver [Pasos manuales](#4-pasos-manuales-puerto-y-cortafuegos)).

Comprobaciones desde la VM:

```sh
curl -s http://127.0.0.1:<puerto>/healthz      # responde: ok
sudo systemctl status forgearrai
sudo journalctl -u forgearrai -n 100 --no-pager
```

### Tokens

Los tokens no están en el repositorio ni en la salida del despliegue. Están en `<root>/shared/.env` de la VM: modo 600, propietario `forgearrai:forgearrai`, así que solo lo pueden leer root y el usuario `forgearrai`. Para usar uno, léelo en la VM sin copiarlo a ningún documento, ticket o historial de chat:

```sh
sudo grep '^FORGE_API_TOKEN=' <root>/shared/.env
```

| Variable | Uso |
|---|---|
| `FORGE_API_TOKEN` | Bearer requerido en `/api/v1`. |
| `FORGE_API_READ_TOKEN` | Bearer aceptado solo en GET y HEAD de `/api/v1`. Vacío lo desactiva. |
| `FORGE_RUNNER_TOKEN` | Bearer requerido en `/runner/v1`. |

Para rotar un token, edita `shared/.env` en la VM y reinicia el servicio (`sudo systemctl restart forgearrai`). El despliegue no lo rota.

## Versiones de runner y servidor

> **Aviso:** un servidor desplegado lleva versión y **deja de dar trabajo a los runners que no la envían**: los anteriores a las cabeceras de versión y los compilados sin versión (`go run`, `go build` sin `-ldflags`, que son `dev`). Hay que reinstalar esos runners (ver [Primera instalación del runner](#primera-instalación-del-runner)); hasta entonces no reciben trabajo.

El servidor decide en `POST /runner/v1/next-action` según las cabeceras `X-Forge-Runner-Version` y `X-Forge-Runner-Update`:

| Servidor | Runner | Respuesta |
|---|---|---|
| `dev` | cualquiera | recibe trabajo |
| con versión | sin cabecera, `dev` u otra versión mayor | 409 `runner_version_incompatible` |
| con versión | misma mayor, actualización `off` | recibe trabajo |
| con versión | misma mayor, actualización `auto`, versión distinta | 409 `runner_update_required` |
| con versión | misma versión | recibe trabajo |

Solo se restringe `next-action`: el registro, `heartbeat`, `result`, `failure` y `events` funcionan con cualquier versión, así que un runner puede terminar el trabajo que ya tiene. El runner rechazado por incompatible lo avisa en su log y sigue preguntando a su ritmo normal.

### Runner del paquete

Cada paquete lleva `bin/runner-linux-amd64`, compilado con la misma versión que el servidor, y su suma en `bin/runner-linux-amd64.sha256`. Es siempre `linux/amd64`, también si la VM (y por tanto el servidor) es `aarch64`; no hay otras plataformas. El servidor lo busca por defecto junto a su ejecutable (`<root>/current/bin`) y lo ofrece a los runners; el despliegue no instala ni arranca ningún runner en la VM.

Antes de parar el servicio, `install.sh` rechaza el paquete si falta el runner o su `.sha256`, si no es ejecutable o si la suma no coincide. En una VM `x86_64` comprueba además que `runner version` coincide con la versión de `VERSION.txt`. Por eso `--rollback` no admite un paquete construido sin runner: para volver a una versión así que siga en `releases/`, usa el [rollback manual](#rollback-manual).

Para compilar un runner con la versión del código que se despliega:

```sh
go build -ldflags "-X main.version=$(scripts/deploy/version.sh)" -o bin/runner ./cmd/runner
```

### Autoactualización del runner

Un runner con versión e instalado con esta estructura se mantiene solo en la versión del servidor:

```
<home>/
├── releases/<versión>/runner
└── current -> releases/<versión>
```

Las secciones de runner de esta guía usan las mismas variables. Defínelas en la máquina del runner antes de ejecutar los comandos:

```sh
home=<directorio-del-runner>                 # p. ej. $HOME/forgearrai-runner; contendrá releases/ y current
server=<URL-del-servidor>                    # p. ej. http://127.0.0.1:<puerto> por el túnel de la sección Acceso
export FORGE_RUNNER_TOKEN=<token>            # FORGE_RUNNER_TOKEN de <root>/shared/.env en la VM (no lo copies a ningún documento)
```

El runner recibe `--server "$server"` (o `FORGE_RUNNER_TOKEN` por el entorno, como arriba); `--token` lo sustituye si lo prefieres por flag.

Para prepararla a mano con el runner recién compilado, y arrancarlo desde la copia de trabajo:

```sh
v=$(bin/runner version)
mkdir -p "$home/releases/$v" && cp bin/runner "$home/releases/$v/runner"
ln -sfn "releases/$v" "$home/current"
"$home/current/runner" worker --server "$server"
```

- Pregunta la versión del servidor al arrancar, entre acciones cada 60 s y en cuanto `next-action` lo rechaza por la versión. Si es distinta (más nueva o más antigua) deja de pedir trabajo; la acción en curso termina y publica su resultado antes.
- Descarga el binario del servidor (o reutiliza una release ya instalada), lo verifica, cambia `current` y se relanza como el mismo proceso, con los mismos argumentos, directorio y entorno, y la misma instancia (fija `FORGEARRAI_INSTANCE_ID` para el proceso nuevo). El runner retira la variable de su entorno al tomar la instancia: sus agentes y herramientas no la heredan.
- Si la actualización falla, `current` no cambia, el error sale en el log y en el visor (`runner watch`) y se reintenta a los 30 s, doblando la espera hasta 10 min, sin pedir trabajo.
- `--self-update=false` (`FORGEARRAI_RUNNER_SELF_UPDATE=false`) lo desactiva: el runner nunca se reemplaza ni se relanza; solo registra en el log que el servidor tiene otra versión. También queda desactivado, con un aviso, en un runner `dev` o sin la estructura anterior. `--install-dir` (`FORGEARRAI_RUNNER_HOME`) indica `<home>` cuando no es el del ejecutable.
- Frente a un servidor `dev` no se actualiza.
- Si `next-action` pide actualizar y la versión del servidor no lo confirma (no responde, o responde la del runner o una sin forma de versión), el runner lo avisa una vez en el log, lo muestra en el visor y vuelve a preguntar con una espera creciente, hasta 15 s.
- No hay recuperación automática si la versión nueva no arranca: sigue [Recuperación manual del runner](#recuperación-manual-del-runner).

### Primera instalación del runner

Los runners ya existentes (sin cabeceras de versión, o compilados con `go build` sin `-ldflags`) no sirven con un servidor versionado: hay que reinstalarlos con este layout. El despliegue no lo hace en tu máquina.

```sh
home=<directorio-del-runner>                 # p. ej. $HOME/forgearrai-runner
server=<URL-del-servidor>                    # como en la sección Autoactualización
export FORGE_RUNNER_TOKEN=<token>            # el de <root>/shared/.env de la VM
v=$(bin/runner version)                      # el runner recién compilado o descargado del servidor
mkdir -p "$home/releases/$v" && cp bin/runner "$home/releases/$v/runner"
ln -sfn "releases/$v" "$home/current"        # enlace relativo: current -> releases/<versión>
"$home/current/runner" worker --server "$server"
```

### Arranque a través de `current`

Arranca siempre el runner como `<home>/current/runner` (en systemd, en el perfil o en un script). Así una actualización cambia `current` y el proceso relanzado sigue por el mismo camino. Si lo arrancas desde otro sitio (p. ej. `bin/runner` o `go run`), la autoactualización se desactiva con un aviso; `--install-dir` (`FORGEARRAI_RUNNER_HOME`) indica `<home>` cuando el ejecutable no está dentro de él.

### Desactivar la actualización

`--self-update=false` o `FORGEARRAI_RUNNER_SELF_UPDATE=false`. El runner no se reemplaza ni se relanza; solo avisa en el log de que el servidor tiene otra versión. Con ello, las actualizaciones son manuales: repite la [primera instalación](#primera-instalación-del-runner) con el binario nuevo. Sin autoactualización, el runner sigue recibiendo trabajo mientras sea de la misma versión mayor que el servidor (ver la tabla de arriba).

### Recuperación manual del runner

Si la versión nueva no arranca o no se puede actualizar, vuelve a la release anterior y desactiva la autoactualización para que no lo intente de nuevo. Usa las variables `home`, `server` y `FORGE_RUNNER_TOKEN` de la sección Autoactualización:

```sh
ls "$home/releases"                          # elige la versión previa
ln -sfn "releases/<versión-previa>" "$home/current.tmp"
mv -T "$home/current.tmp" "$home/current"
"$home/current/runner" version               # debe mostrar <versión-previa>
"$home/current/runner" worker --server "$server" --self-update=false
```

Si no hay ninguna release previa, instala a mano el binario que sí funcione con la primera instalación.

### Riesgo de la descarga sin canal protegido

La autoactualización descarga el binario con el token de runner desde el servidor, y la suma SHA-256 (`X-Checksum-Sha256`) viene del mismo servidor. Esa comprobación solo asegura que el fichero no se corrompió en el camino: no hay firma ni autenticidad del autor. Como el servidor no tiene TLS (ver [Limitaciones](#limitaciones)), quien pueda interponerse en la red o controle el servidor puede servir un binario que pase la verificación. Mitigaciones: TLS delante del servidor (un proxy), limitar el acceso de red al puerto, o desactivar la autoactualización (`--self-update=false`) y distribuir los binarios por un canal de confianza.

## Rollback manual

`install.sh` **no** hace rollback automático. Si falla o recibe una señal antes de pedir el arranque del servicio, vuelve a arrancarlo con lo que apunte `current`. Una vez parado el servicio, la instalación sigue hasta el final aunque se pierda la sesión SSH. Si la instalación falla, el propio script imprime el comando para volver a la versión anterior, siempre que exista. Si el fallo ocurre después de cambiar `current`, la versión anterior sigue en `releases/`.

Para volver atrás a mano:

```sh
ls <root>/releases                                  # elige la versión previa
sudo ln -sfn releases/<versión-previa> <root>/current.tmp
sudo mv -T <root>/current.tmp <root>/current
sudo systemctl reset-failed forgearrai
sudo systemctl restart forgearrai
curl -s http://127.0.0.1:<puerto>/healthz           # debe responder ok
```

Limitaciones del rollback:

- **No deshace las migraciones de base de datos.** Si la versión nueva aplicó migraciones, la anterior arranca contra un esquema que quizá no conoce. Eso no lo revierte este procedimiento.
- Si `current` era una versión con el mismo número que la que falla, sus archivos ya se han reemplazado: no hay a qué volver.
- No hay rollback si no existe ninguna versión previa.

## Restauración de la base de datos (`--restore-db`)

Sirve para cargar en la VM una base de datos que viene de otro sitio (un volcado de producción anonimizado, por ejemplo). No se activa sola: hay que pedirla.

1. Sube el volcado a la VM por tu cuenta (`pg_dump -Fc` o `-Ft`) y anota su ruta absoluta.
2. En la configuración local, define `DEPLOY_DB_DUMP=<ruta-en-la-VM>`. Ten en cuenta que, si el volcado tiene permisos para grupo u otros, el despliegue se los quita (ver [Límites](#restauración-de-la-base-de-datos---restore-db)); el fichero se conserva. Define `DEPLOY_DB_LOCALE` si el volcado no indica el locale.
3. Ejecuta:

```sh
scripts/deploy/deploy.sh --env test --restore-db
```

El despliegue ejecuta primero los tests y el build (salvo `--skip-tests` o `--skip-build`), sube `remote/restore-db.sh` junto con `remote/db-lib.sh` (las funciones de base de datos que usa; deben estar en el mismo directorio en la VM), lo ejecuta como root y después instala la versión, que arranca el servicio.

Lo que hace `restore-db.sh` en la VM:

1. Para el servicio.
2. Restaura el volcado en una base temporal `forgearrai_restore_<fecha>` y comprueba que existen el esquema y las migraciones aplicadas.
3. Copia la base actual a `<root>/backups/` (directorio 700, fichero 600).
4. Sustituye la base por la temporal.

Si falla antes de la sustitución, borra la base temporal y vuelve a arrancar el servicio con la base antigua. Si la restauración falla, el despliegue termina con error y no instala nada; el mensaje de `restore-db.sh` indica en qué estado queda la base.

**Límites** (detallados en `scripts/deploy/remote/restore-db.sh`):

- La sustitución **no es atómica**: el `DROP` y el `RENAME` son sentencias separadas. Si el proceso muere entre ambas, no hay base con el nombre original: la copia comprobada es la temporal y los datos antiguos están en el respaldo.
- **No se deshace.** Ni aunque falle la instalación posterior. Para volver atrás hay que restaurar el respaldo de `<root>/backups/` con las herramientas de PostgreSQL; el script no incluye ese paso.
- Lo que otros clientes escriban tras el respaldo se pierde: la sustitución desconecta a todos. Solo se detiene el servicio.
- No se copian los ajustes ni los permisos de la base (`ALTER DATABASE`, `GRANT ON DATABASE`).
- Los respaldos no se borran nunca.
- **Permisos del volcado.** Si el grupo o los otros tienen algún permiso sobre `DEPLOY_DB_DUMP`, se les quitan (`chmod go-rwx`). El volcado no se borra ni se mueve. Si el cambio falla, el script avisa y sigue.

## Vuelta atrás

Cuando un despliegue con `--backup-db` sale mal, la vuelta atrás tiene dos partes: el código (ver [Rollback manual](#rollback-manual)) y los datos. Esta sección es la de los datos.

La copia previa está en `<root>/backups/predeploy-<UTC>-<anterior>-to-<nueva>.dump` (la ruta aparece en la salida del despliegue, también si la instalación falla). Se hizo con el servicio parado y antes de las migraciones de la versión nueva, así que contiene el estado previo. Sin `--backup-db` no existe esa copia.

1. Vuelve a la versión anterior del código con los comandos de [Rollback manual](#rollback-manual), pero **sin arrancar aún el servicio** (omite el `restart` final).
2. Para el servicio: `sudo systemctl stop forgearrai`.
3. Restaura la copia con el `restore-db.sh` de la **versión que falló**, que es la ruta explícita `<root>/releases/<versión-nueva>/scripts/restore-db.sh`. Tras el paso 1, `<root>/current` apunta a la versión anterior, que puede no traer `scripts/` ni `db-lib.sh`; por eso la ruta no pasa por `<root>/current`. `restore-db.sh` necesita `db-lib.sh` en el mismo directorio, y ambos vienen en el paquete de la versión nueva:

```sh
sudo bash <root>/releases/<versión-nueva>/scripts/restore-db.sh --root <root> --dump <root>/backups/predeploy-<...>.dump
```

   Si la versión anterior sí trae `scripts/` y `db-lib.sh`, es equivalente usar `<root>/releases/<versión-anterior>/scripts/restore-db.sh`.

   `restore-db.sh` comprueba el volcado en una base temporal, hace antes una copia de la base actual (la migrada) en `<root>/backups/` y la sustituye. Deja el servicio parado.
4. Arranca el servicio y comprueba que responde:

```sh
sudo systemctl reset-failed forgearrai && sudo systemctl start forgearrai
curl -s http://127.0.0.1:<puerto>/healthz           # debe responder ok
```

Lo escrito en la base después de la copia se pierde.

Sin `--backup-db` no hay copia y la vuelta atrás solo puede deshacer el código. La base queda con las migraciones de la versión nueva, que no se revierten, y la anterior puede no arrancar contra ella. Si no tienes otra copia de la base (una tuya hecha fuera de esta guía), no hay forma de recuperar los datos anteriores al despliegue; con copia, se pierde solo lo escrito después de ella.

## Limitaciones

- El despliegue no instala ni arranca ningún runner en la VM: el paquete solo lo lleva para que el servidor lo ofrezca, y solo para `linux/amd64`. Los runners se instalan en sus propias máquinas (ver [Runner](#versiones-de-runner-y-servidor)).
- Una VM, un servicio y PostgreSQL en la misma máquina. No hay alta disponibilidad ni réplicas.
- El servidor escucha en todas las interfaces. Sin cortafuegos, el puerto queda abierto en la red; no hay TLS.
- Sin rollback automático y sin migraciones hacia atrás (ver [Rollback manual](#rollback-manual)).
- Los tokens se generan una sola vez, en el aprovisionamiento. Rotarlos es manual.
- Solo Debian y Ubuntu, con `x86_64` o `aarch64`.
- El bloqueo (ver [arriba](#bloqueo-contra-despliegues-simultáneos)) es por VM y solo protege a quien usa `deploy.sh`: quien despliega a mano no lo respeta.
- Si `DATABASE_URL` está definido en el entorno local, los tests de base de datos lo usan. `run-tests.sh` se niega a correr si coincide con `FORGEARRAI_DATABASE_URL`; si no está definido, esos tests se omiten con un aviso.

## Verificación

- **Verificado:** las diez suites de `scripts/deploy/tests/` (con stubs de `ssh`, `rsync`, `systemctl`, `curl` y los comandos de PostgreSQL) pasan en este commit: 0 fallos. `restore_test.sh` omite un caso porque el `pg_dump` local no coincide con la versión del servidor; esa restauración no se ha probado contra PostgreSQL en este entorno. `go test ./...` no se ha ejecutado para esta guía, que no cambia código Go.
- **No verificado:** ningún despliegue real contra una VM. El flujo completo, el acceso por túnel, el rollback manual y la restauración de una base de datos real deben comprobarse en la primera VM de test.
- **Pendiente (manual, en la VM de test):** prueba de vuelta atrás con copia. Desplegar con `--backup-db`; comprobar que `<root>/backups/predeploy-*.dump` se lista con `pg_restore --list`; hacer una vuelta atrás según [Vuelta atrás](#vuelta-atrás) (rollback manual sin arrancar, parada, `sudo bash <root>/releases/<versión-nueva>/scripts/restore-db.sh --root <root> --dump <root>/backups/predeploy-<...>.dump`, arranque); comprobar `/healthz` y que los datos vuelven al estado de la copia. Anotar aquí la fecha y el resultado antes de dar la vuelta atrás por válida.
