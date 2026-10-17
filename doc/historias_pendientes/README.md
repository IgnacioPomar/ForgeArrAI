# Historias pendientes

Trabajo detectado en [`../auditoria_pendientes.md`](../auditoria_pendientes.md) que no se implementa en ese cambio. Cada historia indica problema, alcance, dependencias, criterios de aceptación y preguntas abiertas.

| Historia | Hallazgos |
|---|---|
| [`jwt_agente.md`](jwt_agente.md) | H7 |
| [`autorizacion_flujos_y_login.md`](autorizacion_flujos_y_login.md) | H8, H11, G1, G2 |
| [`backoff_cola_trabajo.md`](backoff_cola_trabajo.md) | H9 |
| [`fase_documentation_y_embeddings.md`](fase_documentation_y_embeddings.md) | H12, H13, H15 |
| [`integracion_forgejo_ci.md`](integracion_forgejo_ci.md) | H14 |
| [`mejoras_de_progreso_y_transiciones.md`](mejoras_de_progreso_y_transiciones.md) | G3, G4 |
| [`deuda_integracion_y_correccion.md`](deuda_integracion_y_correccion.md) | D1–D7 (integración explícita, ignorar e integrar, unidad de corrección) |

No hay historia de persistencia de tareas: la auditoría (H10) confirmó que las tareas ya se persisten en la tabla `tasks` y se restauran al arrancar; solo el README estaba desactualizado.
