# Deuda técnica: integración explícita, ignorar e integrar y unidad de corrección

Límites conocidos del trabajo de «Ignorar e integrar», comentarios, transcripción de la integración y unidad de corrección (commits `20847a6` … `e58ef2f`). Cada punto indica problema, impacto, alcance propuesto y criterio de aceptación. Diseño y piezas: [`../handoffs/ramas_idea_integracion_explicita.md`](../handoffs/ramas_idea_integracion_explicita.md).

## D1. Sin reconciliación tras una caída del servidor en `sync_target`

**Problema.** Si el servidor cae entre el resultado del runner (ya guardado en la cola) y su aplicación en el circuito, el `TaskSync` queda en `running` y la unidad de corrección no llega a añadirse. No hay bucle de reconciliación para estas ejecuciones: `ReconcileIntegrations` solo recorre las ejecuciones con `operation`. Es el mismo hueco que ya tiene `publish_unit`.

**Impacto.** Bajo hoy: una nueva petición de corrección sustituye al sync cuyo item ya terminó (`syncInFlight`), pero la persona no ve que quedó colgado, y el lease de la rama (1 h) lo retiene hasta entonces. Si el merge ya movió la rama de la idea y el servidor no lo registró, el tip del circuito y el de la base de datos difieren hasta que se repita el sync (que lo encuentra con `syncedBy`).

**Alcance.**
1. Un `ReconcileCorrections` junto a `ReconcileIntegrations` que, para un `Sync` en `running`, aplique el resultado guardado de su item o lo cierre como `failed` si el item falló o desapareció.
2. Hacer lo mismo para las publicaciones de unidad (`publish_unit`), que comparten el hueco.
3. Mostrar en el panel un `Sync` en `running` con más de N minutos.

**Aceptación.** Test que mata el circuito tras `q.Complete` y antes de `ResultAccepted`, lo restaura y comprueba que la unidad se añade o que el sync queda `failed` con el lease liberado.

## D2. La política de selección de modelos no se aplica a las unidades de corrección (resuelta)

**Problema original.** La unidad `fix-N` usaba el modelo de ejecución de la idea (o el que la persona escribiera) y el esfuerzo que se indicara, sin selección registrada ni presupuesto, así que las correcciones esquivaban la política.

**Resolución.** Quien crea la corrección elige modelo y esfuerzo; si no elige, se usa `claude-sonnet-5-5` / `medium`.
- `CreateCorrection` rechaza Fable y los esfuerzos fuera de `low|medium|high` (las mismas reglas que `checkDirectTask` y `clampLegacyUnits`) y fija en la unidad una `SelectionSnapshot` (`correctionSelection`).
- Con política publicada: selección `ready` con el modelo y el esfuerzo elegidos, el presupuesto de la banda (la del mismo modelo y esfuerzo; si no hay, la sonnet/medium; si tampoco, la de mayor presupuesto del modelo; sin banda alguna se rechaza con conflicto), la delegación de la política, riesgo R1 con sus comprobaciones y `Total = band.Min`. Se fija con `PinSelection`.
- Sin política: snapshot `Legacy` con 5 USD / 60 min y `BudgetEnforce`, que el circuito hace cumplir (`SelectionSnapshot.BoundLegacy`): tope de coste, límite de tiempo y corte por presupuesto; sin prohibición de delegar.
- El circuito fija la selección al añadir la unidad (`pinSelection`, el mismo helper de `pinSelections`) y `canCorrect` rechaza un snapshot no legacy que no esté `ready` o no tenga modelo. Una `PendingUnit` sin `Selection` conserva el comportamiento anterior.
- La interfaz ofrece selects de modelo (sin Fable) y de esfuerzo, preseleccionados sonnet/medium.

**Límite que queda.** El límite de 3 correcciones convive con el presupuesto por unidad, pero no hay presupuesto agregado de la tarea.

**Cobertura.** Escenarios P1.* de `doc/verificacion_flujo_integracion.md`.

## D3. Un runner antiguo recibe `sync_target` sin entenderlo

**Problema.** La acción reutiliza la capacidad `idea-branches`, que el runner anterior ya anuncia, así que la plataforma no puede distinguir un runner que ejecuta `sync_target` de uno que no.

**Impacto.** Bajo: el runner antiguo toma el item y lo rechaza como `unsupported_action` (no hay rama para ese tipo), y el circuito deja el `Sync` en `failed` sin tocar la tarea. La persona ve un fallo poco explicativo en vez de un aviso al pedir la corrección.

**Alcance.** Anunciar una capacidad propia (`sync-target`) o una versión mínima del runner, y que `CreateCorrection` compruebe que hay un runner que la tiene, como hace `checkRunnableAll` con los modelos.

**Aceptación.** Pedir una corrección sin ningún runner compatible devuelve un conflicto que lo explica y no encola nada.

## D4. El informe final de una integración fallida se reabre al ignorarla

**Problema.** Los informes finales eran inmutables. «Ignorar e integrar» reabre el de la operación fallida (`ReopenIntegrationReport`) para añadir quién decidió, cuándo y por qué, y lo vuelve a cerrar al terminar. Es la única excepción a la regla.

**Impacto.** Entre la reapertura y el cierre, el informe es provisional aunque ya hubiera sido final; quien lo hubiera descargado antes tiene una versión que no menciona la decisión.

**Alcance.** Mantener el informe de fallo intacto y emitir un segundo informe (`integration_override`) enlazado al primero, en lugar de reabrirlo.

**Aceptación.** Un informe final nunca cambia de estado, y la cadena fallo → decisión → resultado se ve en la lista de informes.

## D5. Los comentarios posteriores al cierre no entran en el informe

**Problema.** El informe final copia los comentarios hechos hasta su cierre; los posteriores solo aparecen en la API (`GET …/comments`) y en el panel, no en el informe ni en su Markdown.

**Impacto.** Quien lea solo el informe no ve el contexto añadido después (por ejemplo, el motivo por el que se integró tarde).

**Alcance.** Renderizar los comentarios en vivo en la vista de informes (el contenido sigue siendo inmutable) y avisarlo en el Markdown descargable.

**Aceptación.** La vista del informe lista todos los comentarios de la operación, marcando cuáles son posteriores al cierre.

## D6. Review adversario de la integración mal enfocado (parcialmente resuelto)

**Problema.** El review del punto de control `integration` usa el prompt de la última unidad («revisa solo el commit de HEAD, que implementa esta unidad»), pero `HEAD` es el merge de toda la idea con el destino (123 ficheros en el caso que lo motivó). Revisarlo con un modelo pequeño aporta poco y es lo que más tarda.

**Impacto.** Tiempo y coste en cada integración con el destino movido, y hallazgos que no corresponden a la unidad.

**Ya resuelto.** El revisor ejecutaba otra vez `go build` y toda la suite (incluso con un subagente) aunque las pruebas ya habían pasado sobre ese mismo commit. Ahora recibe en su prompt la lista de checks superados en el candidato y la orden de no repetir la suite (`checksAlreadyPassedNote`). Es una instrucción, no un bloqueo de herramientas: sigue pudiendo ejecutar una prueba concreta.

**Alcance.**
1. Un prompt propio para el review de integración (qué trajo el destino, dónde se solapa con la idea, qué pruebas lo cubren).
2. Mientras tanto, configurar `gates.integration.check_types` sin `review` en el flujo: el circuito lo vuelve a exigir cuando interviene el resolutor.

**Aceptación.** El review de integración recibe el diff del merge contra la idea y contra el destino, y no el texto de una unidad.

## D7. Sin pruebas de interfaz

**Problema.** El diálogo de corrección, la alerta de pruebas fallidas, el botón de override, los comentarios y la transcripción de la integración están comprobados con `vue-tsc` y el build, pero no con un navegador ni con tests de componentes.

**Impacto.** Fallos de maquetación o de estado (por ejemplo `canCorrect` con una idea que cambia de estado mientras se edita el diálogo) pueden pasar desapercibidos.

**Alcance.** Pruebas de componente del `IntegrationPanel` (estados `failed` con y sin pruebas rotas, `stale`, `ready`, sync en conflicto) y una pasada manual con el flujo real.

**Aceptación.** Cada estado del panel tiene un test que comprueba qué botones y alertas muestra.
