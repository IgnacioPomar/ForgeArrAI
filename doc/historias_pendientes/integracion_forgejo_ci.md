# Integración con Forgejo, PR y CI; MCP y mutation testing

Cubre H14 de [`../auditoria_pendientes.md`](../auditoria_pendientes.md).

## Problema

La documentación (`doc/stack_tecnologico…md`, `doc/handoffs/nextCoddingSteps.md`) lista como capacidades posteriores la integración con Forgejo (repositorios, PR, CI), MCP y *mutation testing*. No hay código. La plataforma entrega ramas locales y ejecuta `go test` en la propia plataforma; no abre PR ni lee resultados de CI externos.

## Alcance

1. Cliente de Forgejo: crear rama remota/PR con la descripción de la entrega, leer estado de CI.
2. Registrar en la tarea el enlace al PR y el resultado de CI como evidencia (junto a los checks actuales).
3. Reaccionar al fallo de CI reabriendo el paso correspondiente (por flujo, no por decisión del LLM).
4. Decidir y documentar MCP y *mutation testing*: o se incluyen con criterios propios o se descartan con motivo.

## Dependencias

- Instancia de Forgejo y credenciales (relacionado con `autorizacion_flujos_y_login.md` si Forgejo es el proveedor de identidad).
- Ajustes en el modelo de evidencias por commit de la tarea.

## Criterios de aceptación

- Una tarea terminada puede abrir un PR en Forgejo y la web muestra su enlace y el estado de CI.
- Un CI en rojo deja la tarea en un estado visible y bloquea la finalización hasta resolverlo.
- Tests con un Forgejo simulado para éxito, fallo y error de red.
- Los secretos de Forgejo no aparecen en logs ni en la vista de la tarea.
- MCP y *mutation testing* tienen una decisión escrita (incluir o excluir).

## Preguntas abiertas

- ¿Quién abre el PR: el servidor o el runner?
- ¿El merge es siempre humano?
- ¿Qué checks de CI son obligatorios?
- ¿Mutation testing en CI propio o dentro de la fase de tests?
- ¿Para qué se necesita MCP concretamente?
