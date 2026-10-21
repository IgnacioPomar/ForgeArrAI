#!/usr/bin/env bash
cd /workspaces/ForgeArrAI/web
npm run build
cd /workspaces/ForgeArrAI
DATABASE_URL="$FORGEARRAI_DATABASE_URL" go run ./cmd/server
