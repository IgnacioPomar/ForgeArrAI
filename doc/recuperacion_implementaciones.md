# Reanudar desde la Task fallida

En una historia cuya implementación falló, **Reanudar desde la Task fallida** continúa la misma ejecución en el último paso de agente que falló. **Relanzar desde cero** mantiene su comportamiento anterior: crea otra ejecución y otra rama y ejecuta el plan completo.

La recuperación conserva las Tasks terminadas, sus commits y evidencias, el índice de la Task actual, la rama, el runner propietario, la configuración y el payload original fijado (prompt, modelo, esfuerzo y contexto). No vuelve a generar el plan ni adopta nuevas versiones de workflows. No requiere que el desarrollo pendiente de los ciclos de ramas por Task ya esté integrado.

El runner exige el worktree original y comprueba repositorio, rama y que HEAD descienda del punto guardado. Inspecciona el estado staged, unstaged y untracked y lo comunica al agente junto al plan, el alcance actual y las Tasks anteriores. No ejecuta reset ni clean. Los archivos de entrega de recuperación tienen nombres propios. Un worktree ausente, de otra rama o divergente detiene la acción conservando su contenido.

Se intenta continuar la sesión original. Solo un error explícito de sesión inexistente permite una nueva sesión con todo ese contexto. Un límite temporal del proveedor se registra como `provider_usage_limit`, conserva su mensaje de restablecimiento y requiere intervención manual; no provoca una cadena de reintentos ni una sesión alternativa para eludirlo.

La petición usa el identificador del paso fallido como token: doble clic y repetición son idempotentes y una petición antigua no reintenta un fallo posterior. La historia se bloquea en PostgreSQL y el circuito serializa la transición. Se rechazan ejecuciones activas, cancelaciones, rediseños pendientes, pasos obsoletos y recuperaciones de herramientas o integración, que tienen sus propios requisitos. Si el runner original está desconectado, el trabajo espera a ese runner; no se copia silenciosamente a otro.

Cada recuperación añade una ejecución al historial de la ejecución, un evento `recovery` y una ejecución de implementación nueva. La ejecución fallida y su informe permanecen inmutables. Las métricas del nuevo registro solo incluyen las intervenciones desde el nuevo work item; la salida de la ejecución conserva todo el historial. Las transcripciones tardías se asignan al registro que les corresponde.

## Caso I-79f453c19d

Inspeccionado mediante lecturas de la API y Git el 15 de octubre de 2026:

- Ejecución fallida: `R-ec833feb55`; ejecución: `T-51cedc4b`.
- Estado: `BLOCKED_FAILURE`; índice de Task: 10 (Task 11 de 17).
- Tasks 1–10: `done`; Task actual: `integration_publish`.
- Rama: `forge/idea_unit_branches_explicit_integration`.
- HEAD validado y actual: `c6c020d4127a9d72f21c516354ee0a1a7d28b669`.
- Worktree: `/home/vscode/.forgearr/runner/tasks/T-51cedc4b/worktree`, con cambios parciales staged, incluidos archivos nuevos. No se ha modificado.
- Paso fallido: `T-51cedc4b-u11-implement-r0`.
- Diagnóstico original: `You've hit your session limit · resets 11:40am (UTC)`.

Una vez disponibles de nuevo las cuotas, reiniciar servidor y runner con esta versión, abrir la historia y pulsar **Reanudar desde la Task fallida**. No usar **Relanzar desde cero** si se quiere conservar el avance. El runner debe usar su identidad y directorio de trabajo originales.

La API equivalente es `POST /api/v1/stories/I-79f453c19d/execute`, con cuerpo:

```json
{"resume_failed_item":"T-51cedc4b-u11-implement-r0"}
```

No se ha enviado esta petición durante el desarrollo ni se ha invocado ningún LLM real. Las pruebas de CLI emplean scripts simulados.
