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

## D8. Aceptar un intento del resolutor (resuelta)

**Qué hay.** En cualquier pausa de la resolución (`binary`, `ambiguous`, `budget_exhausted`, `review_unavailable`, `review_findings`, `record_failed`) la persona puede responder `accept_attempt` (`POST …/integrations/{id}/respond`, campo `attempt`; sin él, el último intento que confirmó una resolución). Si ningún intento confirmó nada (p. ej. conflictos binarios sin decidir), no hay nada que aceptar y quedan reintentar, cancelar y la resolución manual.
- El circuito toma la candidata del intento (commit y árbol), la registra con el checkpoint `candidate_created` y el evento `resolution_accepted_by_person` (el autor queda en la decisión; sin `by` es «una persona», como en el override), y la pasa por la puerta de integración completa, con la revisión adversaria si el flujo la tiene (si no, pausa `review_unavailable` y se aprueba como siempre).
- En `review_unavailable` y `review_findings` aceptar la candidata que ya espera equivale a aprobarla.
- Si una comprobación falla, la candidata **no** vuelve al resolutor: la operación pasa a `failed` con su candidata y la persona la integra con «Ignorar e integrar» (motivo y `acknowledge_failing_tests`). El informe de mergeado lo recoge (`AcceptedAttempt`).
- Si la plataforma no puede registrar una resolución que se sostiene (la verificó el runner, o ya pasó la puerta), la operación **no** falla: queda en pausa `record_failed` con la candidata y aceptarla la registra otra vez. Una candidata sin conflictos cuyo «ready» no se registra sigue fallando con su candidata y se integra con el override existente (sus comprobaciones ya pasaron).
- **Intentos anteriores.** La rama candidata solo conserva la resolución del último intento que corrió (los siguientes la devuelven a la punta del destino), así que al publicar una candidata aceptada la plataforma envía `repoint_candidate_ref` y el runner mueve la rama a ella con compare-and-swap, solo si la rama está en la punta del destino o en otro merge de las mismas puntas y la candidata fusiona exactamente `target_tip` e `idea_tip`; cualquier otro estado sigue siendo `stale`. Lo que el resolutor y el runner dijeron de su última resolución (rutas, justificaciones) no se atribuye a un intento anterior y se omite.

**Límite que queda.** Las resoluciones se pierden si se borra `refs/forge/abandoned/<tarea>/<sha>` antes de aceptarlas; la candidata solo existe mientras la operación está en curso. La adopción manual (D9) cubre los casos sin ninguna resolución confirmada.

**Nota sobre el gate de un intento anterior.** Las comprobaciones del gate corren en un worktree desacoplado en la candidata aceptada; `ensureIntegrationCheckWorktree` ya no exige que la rama candidata esté en ella, sino en la candidata o en otro estado de la operación (la punta del destino u otro merge de las mismas puntas, `ownStateOf`). El guardián de refs deja la rama donde estaba y la publicación la mueve (`repoint_candidate_ref`). Lo cubre `TestAcceptingAnEarlierAttemptRunsTheGateAndPublishesItEndToEnd` (arnés real: pausa, rama apartada, aceptar, gate real, `main` en la candidata). El panel deja elegir entre los intentos con commit.

## D9. Adoptar una resolución manual (resuelta)

**Qué hay.** En cualquier pausa de la resolución la persona puede resolver los conflictos en su copia y responder `adopt_manual` (`POST …/integrations/{id}/respond`, campos `commit` y `branch`; el autor, en `by`). La persona hace `git merge --no-ff <punta de la idea>` sobre la punta del destino, resuelve, confirma y empuja la rama.
- El circuito encola una acción `integration_adopt` (capacidad `idea-branches`, en el runner que tiene las ramas, con la rama de la idea arrendada). Mientras el runner la verifica la resolución no está en pausa (`resolution.adopting` guarda la pausa que se respondió).
- El runner (`internal/runner/adopt.go`) trae la rama del `origin` (si no hay `origin` o no la tiene, usa la rama local), y rechaza el commit si: no está en esa rama; sus padres no son **exactamente** `target_tip` e `idea_tip`, en ese orden; quedan marcadores de conflicto (`<<<<<<< `, `|||||||`, `>>>>>>> `) en las rutas que estaban en conflicto o en las que cambió respecto al merge automático; o deja el árbol del destino como estaba (descarta la idea). Un commit así no puede tener rutas sin fusionar. Si pasa, quita el worktree del merge en curso y mueve la rama candidata al commit con compare-and-swap, solo si está en la punta del destino, en otro merge de las mismas puntas o no existe.
- Si lo adopta, el circuito lo trata como un intento aceptado (`takeAttempt`): intento con `manual: true`, checkpoint `candidate_created`, evento `manual_resolution_adopted`, la decisión con el autor, el commit y la rama, y la puerta de integración completa (con la revisión adversaria si el flujo la tiene). Si una comprobación falla no vuelve al resolutor: la operación pasa a `failed` con su candidata y se integra con el override (`acknowledge_failing_tests`).
- Si el runner lo rechaza (o no pudo ejecutarlo), la resolución vuelve a la **misma pausa**, con las mismas preguntas y el motivo en el mensaje, y la persona empuja otro commit o elige otra acción. El invariante queda: una operación con conflictos siempre tiene una acción humana.
- El informe de mergeado marca la resolución como manual y el commit y la rama de la decisión.

**Panel.** `IntegrationPanel.vue` ofrece «Resolver manualmente» en toda pausa de la resolución: la orden `git merge --no-ff`, los padres esperados (destino e idea, en ese orden) y los campos de rama y sha. Cada estado de la operación muestra un bloque «Cómo seguir», y `stale` (y `cancelled`) ofrece «Preparar de nuevo».

**Invariante.** Toda operación con un merge resuelto (padres exactamente `target_tip` e `idea_tip`, sin marcadores ni rutas sin fusionar) tiene una acción humana hacia `integrated`: aceptar el intento, adoptar una resolución manual, integrar con override (motivo y `acknowledge_failing_tests`) o reintentar la publicación bloqueada. La única excepción es `stale`, cuya acción es preparar de nuevo.

**Límite.** Un commit empujado que contiene a propósito una línea que empieza por `<<<<<<< ` (por ejemplo un fixture) se rechaza igualmente: hay que cambiarla antes.
