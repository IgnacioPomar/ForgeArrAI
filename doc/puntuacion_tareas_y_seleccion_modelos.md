# Puntuación de Tasks y selección de modelos

Este documento describe cómo se elige el modelo, el esfuerzo y el presupuesto de cada Task de una ejecución. La decisión no la toma el planificador: la toma una **política de selección** configurable, versionada y fijada en cada ejecución. El planificador solo puntúa.

El código está en `internal/policy` (dominio, validación, selección, servicio y calibración), `internal/planning` (puntuaciones, excepciones y snapshots), `internal/circuit` (presupuesto y pausas), `internal/runner` (imposición en la CLI) y `web/src/views/SelectionPolicy.vue` (la vista de la política). El tour de extremo a extremo está en `internal/runner/policy_e2e_test.go`.

## Principios

1. **El LLM no elige el modelo.** El planificador entrega puntos y motivos por factor, un riesgo y, si hace falta, una solicitud de excepción. El servidor calcula la asignación. Si una salida trae un `model` o un `effort` (planes antiguos o salida malformada), el servidor lo ignora y lo registra; nunca lo lee como decisión.
2. **Todo queda fijado y registrado.** Cada selección guarda la versión de la política, las puntuaciones con su autor y motivo, el total, la banda, el modelo, el esfuerzo, el presupuesto, la excepción y su aprobador. Al crear la ejecución se copia en la Task (`TaskUnit.Selection`) y no vuelve a cambiar.
3. **El riesgo va aparte.** El riesgo (R0–R3) nunca cambia el modelo ni el esfuerzo. Solo añade salvaguardas y comprobaciones obligatorias.
4. **Una desviación es una excepción.** Si una Task necesita un modelo o un esfuerzo fuera de la banda, se pide una excepción. Queda bloqueada hasta que una persona la aprueba o la rechaza.

## Política

La política es una única entidad global. Sigue el patrón de los workflows: un **borrador** editable y **versiones publicadas**, inmutables. El trigger `forbid_published_change()` de la migración `00011_flows_prompts.sql` impide modificar una versión publicada. La última versión publicada es la vigente.

Contenido de una versión (JSON):

```json
{
  "bands": [
    {"min": 0, "max": 2, "model": "claude-haiku-5-5",  "effort": "low",    "budget": {"max_cost_usd": 1,  "max_minutes": 20}},
    {"min": 3, "max": 4, "model": "claude-sonnet-5-5", "effort": "medium", "budget": {"max_cost_usd": 3,  "max_minutes": 40}},
    {"min": 5, "max": 6, "model": "claude-sonnet-5-5", "effort": "high",   "budget": {"max_cost_usd": 6,  "max_minutes": 60}},
    {"min": 7, "max": 8, "model": "claude-opus-5-5",   "effort": "high",   "budget": {"max_cost_usd": 10, "max_minutes": 90}, "warn": "revisar división"}
  ],
  "exceptions": {"models": ["claude-opus-5-5", "claude-fable-5-1"], "efforts": ["high", "xhigh", "max"], "require_approval": true},
  "risk": {"R2": {"required_checks": ["independent_review", "negative_tests"]}, "R3": {"required_checks": ["independent_review", "negative_tests", "failure_recovery"]}},
  "delegation": {"allow_subagents": false, "allowed_subagent_models": [], "shared_budget": true},
  "budget": {"enforce": true, "thresholds": [0.5, 0.8, 1.0]},
  "legacy": "require_scoring"
}
```

Los presupuestos son **valores iniciales a calibrar**, no mediciones.

### Validación al publicar

`policy.Validate` rechaza la publicación si:

- las bandas no cubren 0–8 exactamente, con huecos o solapes;
- un modelo de banda no está en `PlanModels` (los modelos registrados para el planificador);
- una banda usa `xhigh` o `max` como esfuerzo;
- `claude-fable-5-1` aparece en una banda;
- un presupuesto no es positivo;
- un modelo de subagente no está en `PlanModels`;
- `legacy` no es `require_scoring` ni `run_as_planned`.

Una versión publicada no se puede cambiar. Cambiar la política es guardar un borrador y publicarlo como versión siguiente.

### Versiones y auditoría

`GET /api/v1/selection-policy` devuelve la versión activa; `GET …/versions`, el historial; `GET|PUT …/draft` y `DELETE …/draft`, el borrador; `POST …/publish`, la publicación. Cada acción recibe el autor, que se sanea antes de auditarse o registrarse.

## Puntuación por Task

El planificador entrega, por Task, una `assessment`:

```
assessment:
  outcome, acceptance_criteria[], in_scope[], out_of_scope[], entry_points[], fixed_decisions[], open_questions[]
  scores: {uncertainty|coupling|coordination|verification: {points: 0..2|null, reason}}
  risk: {level: R0..R3, reason, environment, permissions, data_class, reversibility, impact_scope}
  exception_request: null | {model, effort, problem, why_high_insufficient, expected_result, extra_budget_usd}
```

Los cuatro factores aportan de 0 a 2 puntos cada uno (total de 0 a 8). Cada punto lleva su motivo.

`policy.Select(assessment, policy)`:

- valida las puntuaciones: un factor sin puntos deja la Task `unscored`; un valor fuera de rango o un motivo vacío la deja `invalid`;
- suma el total y busca la banda que lo cubre: modelo, esfuerzo y presupuesto de la banda;
- una solicitud de excepción deja la Task en `exception_pending` (la banda queda como referencia) hasta que `policy.Decide` la resuelve; una excepción que la política no permite deja la Task `invalid`;
- con `require_approval: false`, la excepción se aprueba automáticamente con el aprobador `policy`.

La complejidad (`low`, `medium`, `high`) se deriva del total (0–2, 3–6, 7–8) para que sigan funcionando `complexity:` y `model_by_complexity` en los workflows.

### Estado de la selección

`UnitSelection.status` puede ser:

| Estado | Significado | ¿Se ejecuta? |
|---|---|---|
| `ready` | Selección calculada, con banda o excepción aprobada | Sí |
| `unscored` | Faltan puntos de algún factor | No |
| `invalid` | Puntuación o riesgo inválidos, o excepción no permitida | No |
| `exception_pending` | Excepción pendiente de decisión | No |
| `exception_rejected` | Excepción rechazada | No |
| `legacy` | Task fuera de la política (ver compatibilidad) | Sí, según la política |

Ninguna Task se ejecuta si está `unscored`, `invalid`, `exception_pending` o `exception_rejected`.

### Revisión antes de ejecutar

Una persona puede corregir las puntuaciones de una Task (`PATCH …/plans/{version}/units/{unit}/scores`) con un motivo obligatorio. El servidor recalcula la selección con la versión activa, guarda la edición con su autor y motivo, y la auditoría registra el estado anterior y el nuevo en `unit_selection_events`. Una corrección que dejaría la Task `invalid` por sus propias puntuaciones y riesgo se rechaza sin guardar nada.

Una excepción se decide con `POST …/units/{unit}/exception` (aprobar o rechazar, con motivo). Aprobarla usa el modelo y el esfuerzo de la solicitud (la banda, si no los indica) y suma el presupuesto extra.

La UI muestra por Task las puntuaciones con sus motivos, el total, la banda, el modelo y el esfuerzo asignados, la versión de la política, el riesgo, las salvaguardas y el estado; y permite corregir puntuaciones y decidir excepciones. `GET /api/v1/stories/{id}/units/selection` devuelve esa vista.

### Simulador

`POST /api/v1/selection-policy/preview` simula la selección de una evaluación con la política que envía el cuerpo, o con la activa si no envía ninguna, y devuelve la asignación. Una política que no valida se rechaza. No guarda nada. La vista de la política tiene un simulador con ese endpoint.

## Riesgo

Los factores de riesgo (entorno, permisos, datos, reversibilidad e impacto) se registran junto a la evaluación. La política asocia a cada nivel R0–R3 sus comprobaciones obligatorias (`risk`).

- Las comprobaciones de un nivel se **suman** a las de los workflows (`GateRequirements`).
- El predicado `unit_risk:<R0..R3>` de los `required_when` de los workflows consulta el nivel de la Task. Un nivel desconocido es un error, como en el resto de predicados.
- Si una salvaguarda de la política no tiene comprobación equivalente en el workflow, la vista de la ejecución la marca como `safeguard_unmet`.

El riesgo nunca modifica el modelo ni el esfuerzo.

## Instantánea al ejecutar

Al ejecutar un plan, `policy.Select` se aplica otra vez con la versión activa a las puntuaciones guardadas. Si la Task se evaluó con otra versión, se registra en `assessed_policy_version`. Si alguna Task no es ejecutable, la ejecución se rechaza y la Task se desbloquea desde la revisión del plan.

`taskUnits()` copia en cada Task de la ejecución (`TaskUnit.Selection`, `SelectionSnapshot`) la selección efectiva:

- versión de la política (y la evaluada, si difiere);
- puntuaciones con sus motivos, y las ediciones;
- total, banda, modelo y esfuerzo;
- presupuesto (coste y minutos) y si la política lo impone (`budget_enforce`), con sus umbrales;
- reglas de delegación;
- salvaguardas de riesgo (`required_checks`);
- excepción, con su solicitud y su decisión (aprobador incluido);
- complejidad;
- los pasos del workflow cuyo modelo fija el workflow (`step_overrides`).

Consecuencias:

- **Publicar una política nueva no cambia las ejecuciones en curso ni las ya creadas.** Solo afecta a la siguiente ejecución.
- **Cambiar la selección de una Task en curso** requiere pausar y reanudar con una corrección explícita (un presupuesto ampliado, por ejemplo). No hay otro camino.
- La API `POST /api/v1/executions` **no acepta** `selection`: lo fija solo el servidor. Ver «Compatibilidad».

## Presupuesto

El presupuesto es por Task. Cada invocación de agente (implementación, correcciones y reintentos) carga su coste y su duración contra el presupuesto de la Task.

- **Umbrales** (50, 80 y 100 %): se emite un evento `threshold` una sola vez por umbral y dimensión.
- **Corte al 100 %**: si la Task agota su presupuesto y necesita otra invocación, no la lanza. La ejecución pausa (`WAITING_HUMAN`, motivo `PauseLimit`) con el commit de trabajo en curso (WIP), si lo hay, y guarda la corrección pendiente.
- **Reanudar** exige una ampliación explícita (`budget.extra_usd` o `budget.extra_minutes`) que deje saldo. Una ampliación que no lo deja se rechaza. La corrección retenida se ejecuta con el saldo nuevo.
- **Imposición en la CLI**: `--max-budget-usd` con el saldo restante y el tiempo máximo con `context.WithTimeout`. El runner mata el proceso al agotar el tiempo.
- **Ejecuciones legacy** no se cortan: solo se registra su consumo.
- **Violaciones**: si un subagente usa un modelo no permitido, se registra un evento `violation` y se genera un hallazgo.

Los importes del coste son estimaciones del cliente (la CLI reporta `total_cost_usd`), no el cargo facturado. Dentro de una invocación, el corte lo hace la CLI y puede excederse en el último turno.

## Compatibilidad

### Ejecuciones ya creadas o en curso

Su `TaskUnit.Model` y `Effort` no se tocan. Sus Tasks se muestran con la insignia «legacy (sin política)». No se les aplica el corte de presupuesto, solo se registra el consumo. La calibración las agrupa bajo `legacy`.

### Planes sin puntuaciones que aún no se han ejecutado

Sus Tasks quedan `unscored`, con la política `legacy: require_scoring`. Para ejecutarlos hay que puntuarlas en la UI o volver a planificar.

La política puede fijar `legacy: run_as_planned`. En ese caso se ejecutan con el modelo y el esfuerzo del plan, restringidos a `PlanModels` y sin `xhigh` ni `max`, y quedan marcadas `legacy`. Un modelo que la política no permite (incluido `claude-fable-5-1`) se recorta: la Task usa el modelo de la ejecución y el aviso queda en el plan.

### Pasos de workflow con modelo fijo

Un paso con `model` explícito o `model_by_complexity` es configuración publicada por personas, no decisión del LLM. Se respeta (por ejemplo, un revisor con modelo fijo). La instantánea lo registra en `step_overrides`: ese paso sobrescribe la selección de la Task. Los pasos con `model: unit` usan la selección de la política.

### Ejecuciones creadas con `POST /api/v1/executions`

No pasan por la política y se tratan como Tasks legacy. No pueden traer `selection`. Los modelos que nombren deben estar entre `--plan-models`, nunca `claude-fable-5-1`, y el esfuerzo se limita a `low`, `medium` o `high`.

## Qué se impone realmente y qué no

| Control | Mecanismo | Efectivo |
|---|---|---|
| Modelo del agente principal | El runner pasa `--model` desde la instantánea; el LLM no participa | **Sí** (runner) |
| Esfuerzo | `--effort` o `--settings effortLevel` | **Sí** (runner, a través de la CLI) |
| Tiempo máximo | `context.WithTimeout` en el runner; el proceso se mata al agotarlo | **Sí** (runner) |
| Coste por invocación | `--max-budget-usd` con el saldo restante de la Task | **Sí**, lo aplica la CLI. Es una estimación del cliente, no el cargo facturado; puede excederse en el último turno |
| Coste agregado por Task (intentos y correcciones) | El circuito acumula `total_cost_usd` y no lanza otra invocación sin saldo; al 100 % pausa con commit WIP | **Sí**, entre invocaciones. Dentro de una invocación depende del límite de la CLI |
| Prohibir subagentes | `--disallowedTools` con las herramientas de delegación (`Task`, `Agent`) cuando `allow_subagents=false` | **Sí** (la CLI). El runner comprueba en `--help` que el flag existe; si no existe, se declara incapaz |
| Modelos permitidos para subagentes | Sin flag de la CLI que los restrinja | **No preventivo.** Se detecta después con `ModelUsage` y `models_used` del evento final; se registra una violación y se genera un hallazgo. Imponerlo requiere soporte del proveedor (lista de modelos permitidos o hook) |
| Presupuesto propio de cada subagente | El coste de los subagentes va incluido en el `total_cost_usd` del padre | Solo como presupuesto compartido; repartir por subagente requiere soporte del proveedor |
| Turnos | Señal registrada en las métricas | **No** se usa como límite |
| Runner Codex | No declara `budget_cap`, `disallow_tools` ni `effort` | **No.** La Task no se asigna a ese runner y se muestra «no ejecutable» con el motivo, si la política exige imponer esos controles |

Lo que el prompt dice al agente sobre presupuesto o delegación es **solo informativo**. La UI y esta documentación no lo presentan como límite.

### Capacidades de los runners

Cada runner anuncia en `AgentInfo` sus `features` (`budget_cap`, `disallow_tools`, `effort`), verificadas en `claude --help`. `checkRunnableAll` exige según la instantánea las capacidades que necesita cada Task (`contracts.RequiredCapabilities`). Un runner que no las anuncia no toma esa Task, y la ejecución informa el motivo.

## Calibración

`GET /api/v1/calibration` agrega las Tasks de las ejecuciones por banda, nivel de riesgo, modelo, esfuerzo y versión de la política, con filtros por historia y por fecha de creación de la ejecución (`since`). Las Tasks sin selección fijada o legacy van bajo la clave `legacy`. Sirve para revisar los presupuestos de cada banda con consumo real; no cambia la política.

## Pruebas

- `internal/policy`: validación de publicación (huecos, solapes, `xhigh`, Fable, modelos no registrados, presupuestos no positivos), inmutabilidad de versiones publicadas, selección por banda, riesgo que solo añade salvaguardas, factores sin puntuar, excepciones pendientes, aprobadas y rechazadas, y calibración.
- `internal/planning`: ingesta de puntuaciones, un `model` propuesto ignorado, excepciones, planes antiguos (`require_scoring` y `run_as_planned`), revisión de puntuaciones y decisión de excepciones. `TestCorrectedScoresAndApprovedExceptionPinTheSnapshot` recorre el camino completo por el servicio: PATCH de puntuaciones, decisión de la excepción, aprobación del plan, ejecución y snapshot fijado (versión activa, puntos corregidos, modelo y esfuerzo aprobados, presupuesto con la excepción y aprobador).
- `internal/circuit`: umbrales del 50 y 80 %, pausa al 100 % con WIP, ampliación y reanudación, ejecuciones legacy sin corte y detección de subagentes con modelos no permitidos.
- `internal/runner`: imposición en la CLI (`--model`, `--effort`, `--max-budget-usd`, `--disallowedTools`, tiempo máximo), capacidades de los runners y el tour de extremo a extremo de `policy_e2e_test.go`: una Task puntuada, con puntuaciones corregidas, una excepción aprobada, una pausa por presupuesto y su reanudación.

El tour no pasa la corrección de puntuaciones ni la aprobación de la excepción por el servidor: las calcula con `internal/policy` y fija la instantánea con `planning.PinSelection`, la misma función que usa el planificador. Lo que sí recorre es la instantánea hasta el runner real y el circuito. La vía del servidor la cubre el test de `internal/planning` citado arriba.

## Fuera de alcance

- Políticas por espacio o cuaderno: solo hay una política global.
- Calibración automática de umbrales.
- Escalado automático de modelo durante la ejecución.
- Imposición preventiva de los modelos de subagentes (requiere soporte del proveedor).
