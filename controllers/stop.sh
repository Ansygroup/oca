#!/bin/bash

# NOCA Controllers Stop Script
# This script stops all running services including those in terminal windows

echo "======================================"
echo "NOCA Controllers Stop Script"
echo "======================================"
echo ""

# Get script directory
SCRIPT_DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" && pwd )"
cd "$SCRIPT_DIR"

# Function to kill processes by port
kill_by_port() {
    local port=$1
    local service_name=$2
    
    echo "Checking port $port for $service_name..."
    
    # Use lsof to find PIDs using the port
    if command -v lsof &> /dev/null; then
        local pids=$(lsof -ti :$port 2>/dev/null)
        if [ ! -z "$pids" ]; then
            echo "Found $service_name process(es) on port $port: $pids"
            for pid in $pids; do
                    kill -TERM $pid 2>/dev/null && echo "  Terminated PID $pid"
            done
            return 0
        fi
    fi
    
    return 1
}

# Function to kill processes by pattern
kill_by_pattern() {
    local pattern=$1
    local service_name=$2
    
    # Find processes matching the pattern
    local pids=$(ps aux | grep -E "$pattern" | grep -v grep | awk '{print $2}')
    
    if [ ! -z "$pids" ]; then
        echo "Found $service_name process(es) via pattern match: $pids"
        for pid in $pids; do
                kill -TERM $pid 2>/dev/null && echo "  Terminated PID $pid"
        done
        return 0
    fi
    
    return 1
}

# Function to stop a service
stop_service() {
    local service_name=$1
    local service_dir=$2
    local port=$3
    
    echo ""
    echo "Stopping $service_name..."
    
    local stopped=false
    
    # Method 1: Kill by port (most reliable)
    if kill_by_port $port "$service_name"; then
        stopped=true
    fi
    
    # Method 2: Kill by process pattern
    # Look for python processes running in the service directory
    if kill_by_pattern "python.*$service_dir.*(run_server|launcher\\.py)" "$service_name"; then
        stopped=true
    fi
    
    # Method 3: Use PID file if available
    if [ -f "logs/${service_dir}.pid" ]; then
        local pid=$(cat "logs/${service_dir}.pid" 2>/dev/null)
        if [ ! -z "$pid" ] && kill -0 $pid 2>/dev/null; then
            echo "Stopping $service_name via PID file (PID: $pid)..."
                kill -TERM $pid 2>/dev/null
            stopped=true
        fi
        rm -f "logs/${service_dir}.pid"
    fi
    
    # Give processes time to terminate gracefully
    if [ "$stopped" = true ]; then
        sleep 2
        
        # Force kill if still running
        kill_by_port $port "$service_name" >/dev/null 2>&1
        kill_by_pattern "python.*$service_dir.*(run_server|launcher\\.py)" "$service_name" >/dev/null 2>&1
        
        echo "✓ $service_name stopped"
    else
        echo "✗ $service_name was not running"
    fi
}

# Main execution
    echo "Stopping all services..."
    
    # Stop all services
    stop_service "Browser Use" "browser_controller" 8001
    stop_service "Computer Interaction" "computer_controller" 8000
    stop_service "Terminal Use" "terminal_controller" 8002
    
# Final cleanup - close any terminal windows that might be hanging
    echo ""
echo "Cleaning up terminal windows..."
    
# Kill any terminal windows that might have our services
# This looks for terminals with our service names in the title or command
for terminal in gnome-terminal xterm konsole terminator; do
    if command -v $terminal &> /dev/null; then
        # Find terminal processes that might be running our services
        pids=$(ps aux | grep -E "$terminal.*((Browser|Computer|Terminal) Use|run_server)" | grep -v grep | awk '{print $2}')
        if [ ! -z "$pids" ]; then
            echo "Closing $terminal windows: $pids"
            for pid in $pids; do
                kill -TERM $pid 2>/dev/null
            done
        fi
    fi
done

# Kill any remaining python/uvicorn processes
remaining=$(ps aux | grep -E "(python.*run_server|uvicorn.*main:app)" | grep -v grep | awk '{print $2}')
    if [ ! -z "$remaining" ]; then
    echo "Cleaning up remaining processes: $remaining"
        for pid in $remaining; do
            kill -TERM $pid 2>/dev/null
        done
    fi
    
# Verify ports are free
    echo ""
    echo "Verifying ports are free..."
    for port in 8000 8001 8002; do
    if lsof -Pi :$port -sTCP:LISTEN -t >/dev/null 2>&1; then
        echo "✗ Port $port is still in use"
        else
        echo "✓ Port $port is free"
        fi
    done
    
    echo ""
    echo "======================================"
    echo "All services stopped"
    echo "======================================"
