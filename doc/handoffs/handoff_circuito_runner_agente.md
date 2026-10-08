# Handoff: circuito servidor, runner, agente y herramientas

**Estado:** especificación para revisión; pendiente de aprobación de las decisiones abiertas.  
**Fecha:** 2026-10-08.  
**Ámbito inicial:** Linux, un proyecto, un runner trabajador, un adaptador de agente y una tarea de desarrollo activa.  
**Referencias:** [secuencia de desarrollo](nextCoddingSteps.md), [MVP](mvp_servidor_flujos_y_persistencia.md), [stack](stack_tecnologico_plataforma_coordinacion_agentes.md), [especificación general](especificacion_plataforma_coordinacion_agentes.md).

## 1. Objetivo y alcance

Completar el circuito de coordinación y demostrar que un agente entrega una implementación, conserva su sesión mientras se ejecutan pruebas y recibe sus fallos para corregirlos. El usuario podrá observar por separado el progreso del agente y la salida de las herramientas en una terminal dividida.

Este documento recoge el diseño discutido y distingue los requisitos de las propuestas todavía pendientes. No afirma que estas capacidades estén implementadas. En el checkout revisado, `cmd/runner` no ejecuta acciones, la API del servidor devuelve `501` y varios paquetes contienen funciones pendientes con tests que fallan.

La prueba inicial del transporte puede utilizar únicamente comandos. El recorrido con agente incorpora parte de la entrega 3 de la secuencia; la terminal incorpora una interfaz operativa local adicional a la UI web prevista. La persistencia sigue siendo necesaria antes de considerar el sistema operativo y recuperable.

## 2. Responsabilidades

| Componente | Responsabilidad |
|---|---|
| Servidor | Guarda definiciones versionadas, estado operativo, resultados y eventos; decide elegibilidad y transiciones deterministas. |
| Runner trabajador | Pide trabajo, mantiene leases, gestiona procesos y sesiones, ejecuta herramientas y publica resultados. |
| Agente IA | Implementa, entrega un handoff, recibe diagnósticos y corrige. |
| Comando de comunicación del agente | Comunica entrega y espera una instrucción dirigida a su sesión. |
| Visor de terminal | Presenta salidas y estados; su cierre no debe detener el trabajador. |

El servidor no ejecuta agentes ni pruebas. El runner interpreta el resultado técnico de las herramientas; el servidor aplica la política del workflow para determinar qué viene después.

## 3. Workflow, ejecución y sesión

- **Definición de workflow:** JSON versionado almacenado en la base de datos; describe pasos, dependencias, condiciones y políticas permitidas. Una instancia fija su versión.
- **Estado de la instancia:** PostgreSQL conserva pasos pendientes, en ejecución, terminados, fallidos o bloqueados, junto con intentos, leases y eventos.
- **Ejecución:** intervención concreta de un agente o herramienta; registra entradas, versión del contrato, intento y resultado.
- **Sesión:** contexto conversacional reutilizable del agente. Puede abarcar varias ejecuciones de implementación y corrección.
- **Workspace:** rama y worktree donde se trabaja; se conserva el commit base y los commits entregados.

Entregar una implementación termina esa intervención y libera su trabajo. La sesión puede seguir abierta mientras se ejecutan pruebas o revisiones. El lease del trabajo entregado no se mantiene artificialmente para conservar la sesión.

La continuidad dentro del ciclo de corrección es parte de este corte. La reutilización avanzada entre tareas distintas sigue siendo posterior, aunque el protocolo debe permitir indicar si se conserva o cierra una sesión.

## 4. Recorrido funcional

```text
Especificación aprobada
  → servidor ofrece implementación
  → runner inicia agente y sesión
  → agente modifica código y entrega commit + handoff
  → agente espera instrucciones
  → runner publica entrega; servidor habilita pruebas
  → runner solicita y ejecuta pruebas sobre el commit entregado
      ├─ tests superados → servidor habilita siguiente paso
      ├─ tests fallidos → servidor solicita corrección en la misma sesión
      │                    → nuevo commit + handoff → nuevas pruebas
      └─ error de ejecución → bloqueo o reintento técnico según política
  → revisión y aceptación humana cuando correspondan
  → instrucción explícita de conservar o cerrar sesión
```

Tests verdes no equivalen por sí solos a aceptación ni cierre de la feature. Una revisión posterior puede solicitar otra intervención del implementador.

Las correcciones generan ejecuciones y resultados nuevos. No se sobrescriben entregas ni pruebas anteriores. Un commit posterior invalida el verde del anterior. El límite de correcciones es explícito y visible; al agotarlo se solicita intervención humana.

## 5. Protocolo servidor ↔ runner

Mantener el modelo pull y los endpoints previstos:

| Operación | Comportamiento requerido |
|---|---|
| `POST /runner/v1/next-action` | Entrega un trabajo elegible con lease; `204` cuando no hay trabajo. |
| `POST /runner/v1/heartbeat` | Renueva el lease de un intento activo. |
| `POST /runner/v1/checkpoint` | Conserva avance recuperable cuando corresponda. |
| `POST /runner/v1/result` | Valida y publica un resultado de forma idempotente. |
| `POST /runner/v1/failure` | Registra un fallo de ejecución tipado. |
| API de contexto | Proporciona entradas, prompts y contratos fijados por versión. |

La publicación confirma que el resultado se guardó. El siguiente trabajo se obtiene mediante otra llamada a `next-action`.

Extender los contratos actuales para identificar la instancia, el step, la ejecución y el intento/lease de forma inequívoca. No basta con `runner_id`: un resultado antiguo del mismo runner debe rechazarse después de reasignar el trabajo.

Para herramientas, suministrar perfil/comando, argumentos, directorio relativo al workspace, timeout y commit objetivo. Para agentes, suministrar agent type versionado, contexto y política de sesión. Los prompts permanecen fuera del JSON del workflow, conforme al MVP.

La asignación debe considerar que una corrección destinada a una sesión viva requiere el runner que la posee. Si ese runner desaparece, aplicar recuperación explícita. Un trabajo que requiere una sesión concreta no se entrega silenciosamente a una sesión distinta.

Añadir una operación pública mínima para crear la instancia inicial y otra para consultar estado, resultados e intentos. Las rutas y DTO definitivos quedan por concretar dentro de las APIs de proyectos/features del MVP.

## 6. Herramientas y evaluación de resultados

«Ejecutar unit tests y comprobar el resultado» se representa como un paso de herramienta. El runner ejecuta el comando y normaliza su salida según un evaluador conocido y configurado. El servidor recibe el resultado estructurado.

Ejemplo ilustrativo, no contrato definitivo:

```json
{
  "step_id": "unit-tests",
  "execution_id": "EX-2",
  "attempt": 1,
  "outcome": "tests_failed",
  "target_commit": "abc123",
  "exit_code": 1,
  "logs_ref": "artifact:EX-2/logs"
}
```

Resultados mínimos: `tests_passed`, `tests_failed` y `execution_error`. Registrar también tiempos, comando ejecutado y diagnóstico cuando esté disponible. Conservar stdout y stderr sin confundirlos con el resultado normalizado.

Un código distinto de cero no permite distinguir siempre un test fallido de un problema de compilación o infraestructura. El evaluador debe usar informes estructurados cuando existan y declarar la clasificación; si es ambigua, conservar el diagnóstico y evitar una corrección automática basada en una clasificación inventada.

Un test fallido es un resultado válido de la herramienta que activa una transición del workflow; no necesariamente un fallo del transporte o del runner. Un timeout, una cancelación o la imposibilidad de arrancar el proceso deben quedar identificados por separado.

Para el primer circuito de comandos, un fallo puede detener el flujo. Para el recorrido con agente, habilitar el ciclo limitado de corrección. La corrección recibe handoff anterior, commit probado y diagnóstico completo.

## 7. Mismo binario, modos diferentes

Propuesta de interfaz a revisar:

```bash
runner worker --server ... --id runner-local
runner agent yield --handoff handoff.json --wait
runner watch
```

Son procesos distintos del mismo binario:

- `worker`: trabajador persistente que coordina servidor, agentes y herramientas.
- `agent yield`: ejecutado por el agente para entregar una intervención y esperar instrucciones.
- `watch`: visor conectado al trabajador.

El comando `yield` verifica y comunica una entrega estructurada. Su salida devuelve una instrucción como `correct`, `continue` o `finish`, con identificadores y referencias de contexto. Los nombres y el esquema final son una propuesta, no una API existente.

El runner no deduce una entrega buscando frases en stdout del agente. La entrega es una señal explícita y validada. Si su publicación falla, no se habilitan pruebas ni se pierde el handoff.

## 8. Protocolo runner ↔ agente

**Propuesta recomendada:** canal local entre el comando `agent yield` y el trabajador, inicialmente un socket Unix en Linux. El trabajador mantiene la comunicación con el servidor y encamina instrucciones a la sesión correcta.

El mensaje de entrega identifica ejecución, sesión, intento, commit y handoff. El acceso al canal debe quedar limitado al entorno de ejecución correspondiente; el agente no adquiere la credencial de servicio del runner. Si hay contenedor, el canal debe exponerse de forma explícita dentro de su entorno.

La alternativa es que el comando contacte directamente al servidor mediante el JWT efímero por ejecución previsto en el MVP. Elegir una de las dos variantes antes de implementar el puente.

Secuencia del puente local:

1. El trabajador recibe la entrega del comando y la publica al servidor.
2. Tras confirmación, marca la intervención como entregada y la sesión como esperando.
3. Sigue solicitando trabajo y puede ejecutar las pruebas mientras `yield` espera.
4. Recibe una acción destinada a esa sesión.
5. Devuelve al comando la instrucción y el contexto correspondiente.
6. El comando termina y el agente continúa leyendo su resultado.

Definir confirmaciones e identificadores idempotentes para que una reconexión no duplique una entrega ni consuma dos veces una instrucción. Una desconexión o espera agotada no significa aprobación ni finalización.

## 9. Concurrencia y ciclo de vida

El trabajador necesita concurrencia para mantener el agente, atender el canal local, renovar leases, ejecutar herramientas y servir al visor. En Go esto puede organizarse con goroutines; no exige un hilo del sistema por agente.

Para el corte inicial basta una sesión de agente con una herramienta ejecutándose mientras el agente espera. No se exige paralelismo entre tareas de desarrollo.

El runner no puede bloquear su bucle hasta que termine el proceso completo del agente: eso impediría obtener las pruebas necesarias para desbloquearlo.

Durante las pruebas el agente debe permanecer en espera sin modificar el workspace. Antes de ejecutarlas, comprobar el commit y que el estado del workspace corresponde a la entrega. Una modificación durante la prueba invalida la verificación. La estrategia de snapshot/worktree de pruebas queda por elegir.

Conservar una sesión admite dos mecanismos, sujetos a las capacidades reales del adaptador:

- Proceso activo con el comando de comunicación en espera.
- Finalización de la intervención y reanudación mediante un identificador de sesión del proveedor.

Un comando bloqueante no garantiza que el agente tolere esperas ilimitadas. Verificar ese comportamiento con el adaptador elegido. Guardar identificador de sesión cuando exista, handoff, commit y resultados para recuperar una interrupción. Si no se puede reanudar, informar de la pérdida de sesión y reconstruir contexto desde artefactos; no prometer continuidad exacta.

Definir cancelación, tiempos máximos de espera y limpieza de procesos. El cierre del visor deja el trabajador activo; detener deliberadamente el trabajador debe cancelar o cerrar sus procesos de forma controlada y registrar lo ocurrido.

## 10. Terminal dividida en Linux

Presentación propuesta:

```text
┌─ Agente: implementador ──────────┬─ Herramientas: tests ───────────┐
│ Progreso y salida del agente    │ $ go test ./...                │
│ Entrega: commit abc123          │ ... salida de pruebas ...      │
│ Estado: esperando pruebas      │ Estado: fallo                  │
├────────────────────────────────┴────────────────────────────────┤
│ Tarea · Sesión · Step actual · Correcciones realizadas/límite    │
└─────────────────────────────────────────────────────────────────┘
```

Requisitos:

- Dos paneles con salida separada y desplazamiento independiente.
- Panel del agente visible durante las pruebas y activo de nuevo al corregir.
- Panel de herramientas con comando, salida y resultado de la ejecución identificada.
- Barra de estado con tarea, sesión, paso, espera/bloqueo y límite de correcciones.
- Reconectar el visor y recuperar estado y salida reciente sin relanzar el trabajo.
- Conservar logs consultables; el renderizado o un visor lento no deben bloquear procesos.
- Capturar stdout/stderr de herramientas. Usar PTY para el agente si su CLI lo requiere, tras validar el adaptador.

**Pendiente:** decidir si el panel del agente es solo de observación o una terminal interactiva. La propuesta inicial es observación; interacción directa exige definir foco, entrada de teclado y coordinación con las instrucciones del workflow. No se considera una decisión ya aprobada.

## 11. Persistencia y recuperación

PostgreSQL es autoritativo para estado, ejecuciones, leases y eventos. El expediente Git del servidor conserva versiones documentales; los commits de código pertenecen al repositorio del proyecto.

- Publicar resultados con idempotencia y validar lease, intento, entradas y esquema.
- Mantener referencias exactas a commit de código y versión documental.
- Recuperar trabajos tras lease vencido con límites de intentos.
- Guardar metadata de sesión suficiente para intentar reanudación; no confundir sesión registrada con proceso aún vivo.
- Tras reinicio, reconciliar estado del servidor y procesos/sesiones del runner antes de retomar trabajo.
- Coordinar publicación Git/DB conforme al MVP: leer siempre la instantánea publicada por PostgreSQL.
- No almacenar credenciales en artefactos ni logs.

El contrato actual necesita ampliación: `RunnerAction` no contiene todavía comando, contexto o sesión, y la identidad del intento debe reforzarse para impedir publicaciones obsoletas.

## 12. Orden de implementación

1. Acordar contratos y resolver las decisiones bloqueantes de la sección 14.
2. Implementar creación/consulta de trabajo y circuito de comandos con resultados reales, heartbeat y fallos tipados.
3. Incorporar persistencia, leases e idempotencia y verificar recuperación.
4. Implementar el adaptador de agente y el puente de entrega/espera. Probar primero una espera y devolución de mensaje.
5. Integrar implementación → tests → corrección limitada en la misma sesión.
6. Añadir el visor de terminal desacoplado, con dos paneles.
7. Validar una tarea pequeña real, revisión y aceptación humana.

Para los bucles, validar dependencias acíclicas dentro del plan y representar las correcciones mediante intentos/rondas explícitos o una construcción permitida del workflow. No introducir un ciclo arbitrario que contradiga la validación del DAG. La representación definitiva queda pendiente.

## 13. Criterios de aceptación

| Escenario | Resultado esperado |
|---|---|
| Comando satisfactorio | Se ejecuta realmente y su salida, código y resultado se consultan por API. |
| Entrega del agente | El servidor registra handoff y commit; la intervención termina y la sesión queda esperando. |
| Pruebas fallidas | Se registran para el commit entregado y el diagnóstico vuelve a la misma sesión para corregir. |
| Corrección | Nueva ejecución y commit; se repiten las pruebas y se conserva la historia anterior. |
| Pruebas superadas | El servidor habilita el siguiente paso; no se declara aceptación implícita. |
| Error técnico | Se distingue de un defecto detectado por tests y se aplica la política correspondiente. |
| Límite de correcciones | Se bloquea y solicita intervención humana sin ciclos ilimitados. |
| Publicación repetida | Se devuelve el recibo previo sin duplicar resultado ni transición. |
| Resultado de intento antiguo | Se rechaza aunque proceda del mismo runner. |
| Reinicio del servidor | Se conservan tareas, resultados y estado operativo. |
| Pérdida del agente o runner | Se registra la interrupción y se recupera según capacidades, sin afirmar una sesión inexistente. |
| Terminal | Agente y tests se observan por separado; cerrar/reabrir el visor no interrumpe el trabajo. |
| Cambio de commit | No se reutiliza un verde de otro commit como verificación del actual. |

## 14. Decisiones abiertas para revisión

| Decisión | Propuesta | Impacto |
|---|---|---|
| Agente inicial | Elegir un CLI/adaptador concreto y verificar espera y reanudación. | Bloquea el diseño final del ciclo de vida y PTY. |
| Canal del comando de agente | Socket Unix hacia el trabajador. | Determina transporte local y acceso desde contenedores. |
| Espera | Proceso activo para el recorrido corto; reanudación cuando el adaptador lo permita. | Requiere concretar timeouts y tratamiento de esperas humanas. |
| Correcciones | Límite configurable; tres como ejemplo para revisar. | Determina cuándo escalar al usuario. |
| Workflow del bucle | Rondas/intentos explícitos compatibles con dependencias acíclicas. | Bloquea la definición JSON final. |
| Terminal | Observación inicial; interacción directa pendiente de respuesta. | Determina manejo de entrada y alcance de la TUI. |
| Pruebas | Perfil por proyecto y evaluador de resultados conocido. | Determina clasificación de fallos e informes. |
| Workspace de pruebas | Snapshot separado o garantía comprobable de inmovilidad. | Garantiza que se verifica el commit entregado. |
| Creación y consulta | Subconjunto de API de proyectos/features del MVP. | Falta fijar rutas y DTO mínimos. |
| Conservación de sesión | Cierre explícito decidido por workflow; definir política de espera. | Evita cerrar al implementador antes de una revisión. |

## 15. Fuera del corte inicial

Múltiples tareas concurrentes, selección avanzada de modelos, reutilización de sesiones entre proyectos, pgvector, MCP, editor visual, integración completa Forgejo/CI, mutation testing y publicación automática de manuales. La UI web del MVP continúa en la secuencia general; el visor local cubre la observación del runner.
