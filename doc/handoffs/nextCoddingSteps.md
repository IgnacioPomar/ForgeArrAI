# Próximos pasos de desarrollo

**Estado:** secuencia de desarrollo aceptada  
**Fecha:** 2026-10-08  
**Referencias:** [MVP del servidor](mvp_servidor_flujos_y_persistencia.md), [stack tecnológico](stack_tecnologico_plataforma_coordinacion_agentes.md) y [especificación general](especificacion_plataforma_coordinacion_agentes.md).

## Objetivo

Poder utilizar ForgeArrAI cuanto antes para desarrollar el propio proyecto, mediante entregas pequeñas que completen recorridos de extremo a extremo. El MVP documentado sigue siendo el objetivo de llegada; esta secuencia determina el orden de implementación de un subconjunto coherente de su arquitectura.

Se parte de la capacidad de ejecutar comandos del runner indicada por el usuario. En el checkout revisado, el runner Go todavía tiene pendiente ejecutar las acciones recibidas y los endpoints del servidor devuelven `501`. Hay contratos y tests que describen comportamiento aún sin implementar; la suite actual no está verde.

## 1. Circuito servidor → runner → resultado

**Resultado utilizable:** crear un trabajo, ejecutar un comando y consultar su resultado.

- Conectar `next-action`, `heartbeat`, `result` y `failure` con la cola.
- Completar el contrato público con comando, argumentos, directorio de ejecución, timeout y contexto necesario.
- Integrar la capacidad existente de ejecución del runner.
- Registrar estado, salida, código de salida e intento de ejecución.
- Definir cómo se crea el trabajo inicial y cómo se consulta su resultado mediante la API.
- Verificar el recorrido con una herramienta, por ejemplo `go test ./...`, antes de incorporar un agente.

**Criterio de aceptación:** un trabajo creado por API llega al runner y su resultado real puede consultarse. Un comando fallido queda registrado como fallo; nunca se confirma trabajo ficticio. Si se usa almacenamiento temporal durante esta entrega, se considera una demostración de integración.

## 2. Persistencia y recuperación

**Resultado utilizable:** el circuito conserva su estado y puede recuperarse de interrupciones.

- Incorporar PostgreSQL y migraciones para el conjunto mínimo de entidades necesario para el recorrido.
- Persistir trabajos, intentos, leases y eventos; PostgreSQL es autoritativo para el estado operativo.
- Reclamar trabajo de forma atómica y recuperar leases vencidos con límites de intentos visibles.
- Rechazar publicaciones de intentos que ya no tienen un lease válido.
- Aplicar idempotencia a la publicación de resultados.
- Incorporar el expediente Git documental mínimo: petición, especificación y resultado, con versiones inmutables y referencias a commits publicados.
- Establecer la identidad del runner y la autenticación mínima necesaria para operar el circuito.

**Criterio de aceptación:** crear una tarea por API, ejecutarla, persistir su resultado y consultarlo después de reiniciar el servidor. Verificar también recuperación tras pérdida del runner, rechazo de resultados de un intento antiguo y publicación repetida sin duplicados.

Este es el primer hito operativo completo de la secuencia.

## 3. Primera tarea real de desarrollo

**Resultado utilizable:** ForgeArrAI realiza una modificación pequeña y verificable del propio proyecto.

Empezar con un proyecto, un runner, un adaptador de agente y especificaciones redactadas y aprobadas por el usuario. El flujo inicial es:

```text
Especificación aprobada
  → implementación en worktree
  → pruebas
  → corrección limitada si hay fallos
  → revisión
  → aceptación humana
```

- Fijar la versión de la especificación y el commit base de cada ejecución.
- Ejecutar la implementación en una rama y un worktree propios.
- Conservar un handoff con cambios, referencias y resultado.
- Asociar las pruebas al commit exacto; cambios posteriores invalidan el verde anterior.
- Hacer visibles el límite de correcciones y los bloqueos que requieren intervención humana.
- Registrar revisión y aceptación sobre versiones concretas.
- Si el agente accede directamente a la API, usar el JWT efímero por ejecución previsto en el MVP.

**Criterio de aceptación:** una tarea pequeña produce una rama y un commit revisables, un handoff y pruebas del commit entregado. El usuario puede aceptar o rechazar el resultado y consultar el expediente completo.

En este punto se empieza a usar ForgeArrAI para avanzar su propio desarrollo. El diseño y la planificación siguen siendo humanos hasta automatizarlos en la entrega 5.

## 4. Interfaz mínima de supervisión

**Resultado utilizable:** supervisar el trabajo y resolver pendientes desde una pantalla.

- Lista de tareas con estado, última actividad y bloqueo.
- Detalle con petición, especificación, resultados, commits, pruebas y timeline.
- Bandeja de preguntas y aprobaciones pendientes.
- Estado básico de runners y trabajo asignado.
- Polling REST para actualizar las vistas; SSE puede incorporarse después.

**Criterio de aceptación:** el usuario identifica qué está ejecutándose, qué ha fallado y qué necesita su intervención, y puede consultar y aprobar una versión concreta desde la interfaz. El expediente sigue disponible sin un runner conectado.

La API o una CLI mínima permiten operar las primeras entregas. Evitar desarrollar una CLI extensa antes de esta interfaz.

## 5. Automatizar diseño y planificación

**Resultado utilizable:** convertir una idea en un PBI aprobado y en fases ejecutables.

- Incorporar el workflow de diseño: lector → analista → preguntas humanas cuando correspondan → adversario → resolución → aprobación.
- Versionar agent types, prompts, contratos y artefactos consumidos por cada ejecución.
- Vincular revisiones y aprobaciones a las versiones exactas correspondientes.
- Incorporar el planner, validar referencias y ausencia de ciclos, y materializar fases y dependencias.
- Ofrecer al runner las fases elegibles según estado persistido y reglas deterministas.
- Empezar con workflows preconfigurados y versionados, seleccionables por proyecto; posponer el editor visual.

**Criterio de aceptación:** una idea llega a PBI aprobado, se divide en fases y recorre implementación, fallo de pruebas, corrección y aceptación. Preguntas, revisiones, decisiones y resultados quedan consultables, incluso sin runners conectados.

## Reordenación 2026-10-08: fase "Idea → Plan → revisión adversaria"

Antes de la entrega 3 se inserta una versión rápida de las entregas 2, 4 y 5 centrada en el modo plan fuera del IDE: idea en Markdown → ejecución en modo plan en el runner (modelo elegible, Opus 5.5 por defecto) → plan `.md` + preguntas `.json` + subagentes `.json` → bucle de rondas hasta `plan_ready` → revisión adversaria opcional con Codex. Plan detallado y decisiones: [plan de la fase](fase_idea_plan_revision.md).

- Solo PostgreSQL (sin expediente Git) en esta versión.
- Rondas con modo seleccionable en la interfaz: `resume` (por defecto) o `stateless`.
- Se guarda todo para análisis posterior; la definición de «desviación» queda para otra fase.
- Conectar el plan aprobado con el circuito de desarrollo queda fuera de esta fase.

**Línea base verificada:** `go test ./...` pasa en circuit, runner, server, watch y work; tenían skips en `auth`, `feature`, `plan` y `progress` (esqueletos sin implementar; `feature`, `plan` y `progress` se retiraron después, ver [auditoría](../auditoria_pendientes.md)). `claude` y `codex` no están instalados en el devcontainer; `psql` sí.

**Estado:** implementada (ver «Estado de implementación» en el [plan de la fase](fase_idea_plan_revision.md)). Las pruebas usan los binarios de `claude` y `codex` de las extensiones de VS Code; la imagen del devcontainer los instala en `PATH` al reconstruirla.

## Capacidades posteriores

Incorporar después de validar los recorridos anteriores:

- pgvector y recuperación semántica.
- Adaptador MCP.
- Múltiples proveedores y selección avanzada de modelos.
- Reutilización avanzada de sesiones entre tareas; la continuidad del agente dentro del ciclo de corrección se contempla en el handoff del circuito.
- Paralelismo avanzado y conflictos semánticos.
- Integración completa con Forgejo, PRs, CI y webhooks.
- Mutation testing y la cadena completa de agentes de calidad de `Referencias/teoria.md`.
- Actualización automática y publicación aprobada del manual.
- Editor visual de workflows y observabilidad ampliada.

## Orden de verificación

Priorizar pruebas del comportamiento que hace fiable cada entrega: recorrido API–runner, recuperación tras reinicio, expiración de leases, resultados obsoletos, idempotencia, versiones aprobadas y pruebas vinculadas a commits. Completar los tests existentes pertinentes a cada capacidad antes de darla por terminada.

El siguiente tema de diseño es la entrega 1: **Circuito servidor → runner → resultado**. Sus contratos, creación del trabajo, consulta del resultado y comportamiento ante fallos deben concretarse antes de implementarla.

El diseño discutido se recoge en [Handoff: circuito servidor, runner, agente y herramientas](handoff_circuito_runner_agente.md), incluyendo continuidad de sesión, correcciones y terminal dividida. Ese documento está pendiente de revisión y amplía el recorrido inicial con capacidades de las entregas posteriores.

## Actualización 2026-10-15: integración explícita

La integración automática de la entrega (rebase + fast-forward al terminar la tarea) queda sustituida, para las tareas nuevas, por ramas por idea y por unidad, una integración `merge --no-ff` que decide una persona y la limpieza de la copia local al archivar. Diseño, piezas y verificación: [ramas_idea_integracion_explicita.md](ramas_idea_integracion_explicita.md). Las tareas restauradas sin `lifecycle` conservan el ciclo heredado.
