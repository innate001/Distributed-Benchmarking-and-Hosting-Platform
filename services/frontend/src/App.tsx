import React, { useState, useEffect, useRef } from 'react'
import { 
  Trophy, 
  UploadCloud, 
  Activity, 
  Clock, 
  CheckCircle, 
  XCircle, 
  Search, 
  Zap, 
  AlertTriangle,
  Server,
  FileCode,
  TrendingUp,
  Terminal as TerminalIcon,
  RefreshCw,
  Info
} from 'lucide-react'
import './App.css'

interface Submission {
  id: string;
  contestant_id: string;
  status: string;
  correctness_score: number;
  latency_score: number;
  throughput_score: number;
  raw_sustained_tps: number;
  final_score: number;
  created_at: string;
  error_msg?: string;
}

interface MetricUpdate {
  run_id: string;
  time: string;
  p50_latency_us: number;
  p90_latency_us: number;
  p99_latency_us: number;
  throughput_tps: number;
  error_rate: number;
}

interface RunStatusUpdate {
  run_id: string;
  contestant_id: string;
  status: string;
  endpoint_url?: string;
  error_msg?: string;
  timestamp: string;
}

function App() {
  // Global States
  const [wsStatus, setWsStatus] = useState<'CONNECTING' | 'CONNECTED' | 'DISCONNECTED'>('CONNECTING')
  const [leaderboard, setLeaderboard] = useState<Submission[]>([])
  const [recentSubmissions, setRecentSubmissions] = useState<Submission[]>([])
  const [activeRun, setActiveRun] = useState<{
    run_id: string;
    contestant_id: string;
    status: string;
    endpoint_url?: string;
    error_msg?: string;
    metrics: MetricUpdate[];
  } | null>(null)

  // Navigation & UI States
  const [activeTab, setActiveTab] = useState<'leaderboard' | 'launchpad' | 'analytics' | 'telemetry'>('leaderboard')
  const [transitioning, setTransitioning] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [selectedContestant, setSelectedContestant] = useState<string | null>(null)
  
  // Custom Cursor Physics & Inertia Easing
  const cursorRef = useRef({ x: -100, y: -100 })
  const ringRef = useRef({ x: -100, y: -100 })
  const [cursorPos, setCursorPos] = useState({ x: -100, y: -100 })
  const [ringPos, setRingPos] = useState({ x: -100, y: -100 })
  const [isTouchDevice, setIsTouchDevice] = useState(false)

  // Custom card glare tracking spotlight
  const handleCardMouseMove = (e: React.MouseEvent<HTMLDivElement>) => {
    const card = e.currentTarget
    const rect = card.getBoundingClientRect()
    const x = e.clientX - rect.left
    const y = e.clientY - rect.top
    card.style.setProperty('--mouse-x', `${x}px`)
    card.style.setProperty('--mouse-y', `${y}px`)
  }

  // Smooth delayed transition handling for staggered tabs
  const handleTabChange = (tab: 'leaderboard' | 'launchpad' | 'analytics' | 'telemetry') => {
    if (tab === activeTab) return
    setTransitioning(true)
    addLog(`Transitioning viewport: [${tab.toUpperCase()}]`)
    setTimeout(() => {
      setActiveTab(tab)
      setTransitioning(false)
    }, 150) // Cinematic tab swap phase delay
  }

  // Track cursor position and update ring position loop
  useEffect(() => {
    const checkTouch = () => {
      setIsTouchDevice('ontouchstart' in window || navigator.maxTouchPoints > 0)
    }
    checkTouch()

    const handleMouseMove = (e: MouseEvent) => {
      cursorRef.current = { x: e.clientX, y: e.clientY }
      setCursorPos({ x: e.clientX, y: e.clientY })
    }

    window.addEventListener('mousemove', handleMouseMove)

    let animationFrameId: number
    const updateRing = () => {
      const ease = 0.15 // Ring lag factor
      const dx = cursorRef.current.x - ringRef.current.x
      const dy = cursorRef.current.y - ringRef.current.y
      
      ringRef.current.x += dx * ease
      ringRef.current.y += dy * ease
      
      setRingPos({ x: ringRef.current.x, y: ringRef.current.y })
      
      animationFrameId = requestAnimationFrame(updateRing)
    }
    animationFrameId = requestAnimationFrame(updateRing)

    return () => {
      window.removeEventListener('mousemove', handleMouseMove)
      cancelAnimationFrame(animationFrameId)
    }
  }, [])

  // Submission Uploader States
  const [contestantIdInput, setContestantIdInput] = useState('')
  const [selectedFile, setSelectedFile] = useState<File | null>(null)
  const [isUploading, setIsUploading] = useState(false)
  const [uploadProgress, setUploadProgress] = useState('')
  const [uploadError, setUploadError] = useState<string | null>(null)
  const [uploadSuccess, setUploadSuccess] = useState<string | null>(null)
  const [isDragOver, setIsDragOver] = useState(false)

  // Real-Time Log Console State
  const [consoleLogs, setConsoleLogs] = useState<string[]>([
    "System initialized. Core containers online.",
    "PostgreSQL Hypertable 'run_metrics' verified.",
    "Redis stream telemetry.raw operational.",
    "MinIO bucket 'submissions' synced."
  ])

  const fileInputRef = useRef<HTMLInputElement>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const consoleBottomRef = useRef<HTMLDivElement>(null)

  // Append a console log helper
  const addLog = (msg: string) => {
    const timestamp = new Date().toLocaleTimeString()
    setConsoleLogs(prev => [...prev, `[${timestamp}] ${msg}`].slice(-80))
  }

  // Auto scroll console to bottom
  useEffect(() => {
    if (consoleBottomRef.current) {
      consoleBottomRef.current.scrollIntoView({ behavior: 'smooth' })
    }
  }, [consoleLogs])

  // Establish WebSocket connection with retry mechanisms
  useEffect(() => {
    let retryTimeout: ReturnType<typeof setTimeout>;

    function connectWS() {
      setWsStatus('CONNECTING')
      addLog("Connecting to WebSocket Leaderboard Server...")
      const socket = new WebSocket('ws://localhost:8082/ws')
      wsRef.current = socket

      socket.onopen = () => {
        setWsStatus('CONNECTED')
        addLog("WebSocket stream connected successfully. Hydrating telemetry metrics.")
      }

      socket.onmessage = (event) => {
        const payload = JSON.parse(event.data)
        
        switch (payload.type) {
          case 'init':
            setLeaderboard(payload.leaderboard || [])
            setRecentSubmissions(payload.recent || [])
            addLog(`Hydration complete. Loaded ${payload.leaderboard?.length || 0} top contestant ranks.`)
            
            // Check if any recent submission is in an active in-progress state
            const active = payload.recent?.find((s: Submission) => 
              s.status === 'deploying' || s.status === 'running' || s.status === 'validating'
            )
            if (active) {
              setActiveRun({
                run_id: active.id,
                contestant_id: active.contestant_id,
                status: active.status,
                metrics: []
              })
              addLog(`Active benchmark session detected: Contestant ${active.contestant_id} (${active.id.slice(0,8)})`)
            }
            break

          case 'status_update':
            const statusUpdate: RunStatusUpdate = payload.data
            addLog(`Status transition: ${statusUpdate.contestant_id} -> [${statusUpdate.status.toUpperCase()}]`)
            
            // Update active run state
            if (statusUpdate.status === 'finished' || statusUpdate.status === 'failed') {
              if (activeRun?.run_id === statusUpdate.run_id) {
                setActiveRun(prev => prev ? { ...prev, status: statusUpdate.status, error_msg: statusUpdate.error_msg } : null)
                // Let active run hang for 10 seconds in finished state then clear
                setTimeout(() => {
                  setActiveRun(null)
                }, 10000)
              }
            } else {
              // Active run state changed
              setActiveRun(prev => {
                if (prev && prev.run_id === statusUpdate.run_id) {
                  return {
                    ...prev,
                    status: statusUpdate.status,
                    endpoint_url: statusUpdate.endpoint_url || prev.endpoint_url,
                    error_msg: statusUpdate.error_msg
                  }
                }
                return {
                  run_id: statusUpdate.run_id,
                  contestant_id: statusUpdate.contestant_id,
                  status: statusUpdate.status,
                  endpoint_url: statusUpdate.endpoint_url,
                  metrics: []
                }
              })
            }

            // Refresh recent lists
            setRecentSubmissions(prev => 
              prev.map(sub => sub.id === statusUpdate.run_id ? { 
                ...sub, 
                status: statusUpdate.status, 
                error_msg: statusUpdate.error_msg 
              } : sub)
            )
            break

          case 'metric_update':
            const metric: MetricUpdate = payload.data
            
            setActiveRun(prev => {
              if (prev && prev.run_id === metric.run_id) {
                const updatedMetrics = [...prev.metrics, metric].slice(-30)
                return {
                  ...prev,
                  status: 'running',
                  metrics: updatedMetrics
                }
              }
              return prev
            })
            break

          case 'final_score':
            const finalScore: Submission = payload.data
            addLog(`Score Finalized: ${finalScore.contestant_id} achieved composite score of ${finalScore.final_score.toFixed(4)}`)
            
            if (activeRun?.run_id === finalScore.id) {
              setActiveRun(prev => prev ? { ...prev, status: 'finished' } : null)
              setTimeout(() => {
                setActiveRun(null)
              }, 10000)
            }

            // Update leaderboard & recent submissions
            setLeaderboard(prev => {
              const filtered = prev.filter(s => s.contestant_id !== finalScore.contestant_id)
              return [...filtered, finalScore].sort((a, b) => b.final_score - a.final_score)
            })

            setRecentSubmissions(prev => {
              const exists = prev.some(s => s.id === finalScore.id)
              if (exists) {
                return prev.map(s => s.id === finalScore.id ? finalScore : s)
              }
              return [finalScore, ...prev].slice(0, 15)
            })
            break

          default:
            console.warn('Unknown event type received:', payload.type)
        }
      }

      socket.onclose = () => {
        setWsStatus('DISCONNECTED')
        addLog("WebSocket disconnected. Attempting retry in 3 seconds...")
        retryTimeout = setTimeout(connectWS, 3000)
      }

      socket.onerror = () => {
        addLog(`WebSocket connection encountered an error.`)
      }
    }

    connectWS()

    return () => {
      clearTimeout(retryTimeout)
      if (wsRef.current) {
        const socket = wsRef.current
        
        // Detach React state handlers to prevent memory leaks/state updates on unmounted component
        socket.onopen = null
        socket.onmessage = null
        socket.onerror = null
        socket.onclose = null
        
        if (socket.readyState === WebSocket.OPEN) {
          socket.close()
        } else if (socket.readyState === WebSocket.CONNECTING) {
          // Prevent the "closed before connection established" browser warning by
          // waiting for the socket to finish connecting before closing it cleanly.
          socket.addEventListener('open', () => {
            socket.close()
          }, { once: true })
        }
      }
    }
  }, [])

  // Drag and drop events for file uploader
  const handleDragOver = (e: React.DragEvent) => {
    e.preventDefault()
    setIsDragOver(true)
  }

  const handleDragLeave = () => {
    setIsDragOver(false)
  }

  const handleDrop = (e: React.DragEvent) => {
    e.preventDefault()
    setIsDragOver(false)
    if (e.dataTransfer.files && e.dataTransfer.files.length > 0) {
      setSelectedFile(e.dataTransfer.files[0])
      addLog(`ELF Binary dropped: ${e.dataTransfer.files[0].name}`)
    }
  }

  const handleFileSelect = (e: React.ChangeEvent<HTMLInputElement>) => {
    if (e.target.files && e.target.files.length > 0) {
      setSelectedFile(e.target.files[0])
      addLog(`ELF Binary selected: ${e.target.files[0].name}`)
    }
  }

  // Trigger submission file upload API
  const handleUploadSubmit = async () => {
    if (!selectedFile) {
      setUploadError('Please select or drop a Linux binary file first.')
      return
    }
    if (!contestantIdInput.trim()) {
      setUploadError('Please specify a valid Contestant ID.')
      return
    }

    setIsUploading(true)
    setUploadProgress('Compressing & Uploading Binary...')
    setUploadError(null)
    setUploadSuccess(null)
    addLog(`Initiating ELF binary upload for contestant: ${contestantIdInput.trim()}`)

    const formData = new FormData()
    formData.append('file', selectedFile)
    formData.append('contestant_id', contestantIdInput.trim())

    try {
      const response = await fetch('http://localhost:8081/api/submissions', {
        method: 'POST',
        body: formData,
      })

      const data = await response.json()
      if (response.ok) {
        setUploadSuccess(`Launch Successful! Initializing Sandbox run ID: ${data.run_id}`)
        addLog(`ELF uploaded successfully. Created Sandbox Task [${data.run_id.slice(0, 8)}]`)
        setSelectedFile(null)
        setContestantIdInput('')
      } else {
        setUploadError(data.error || 'Submission failed: Unspecified upload error.')
        addLog(`Upload failed: ${data.error || 'Unspecified error'}`)
      }
    } catch (err: any) {
      setUploadError(`Failed to connect to Submission API: ${err.message}`)
      addLog(`API Connection Error: ${err.message}`)
    } finally {
      setIsUploading(false)
      setUploadProgress('')
    }
  }

  // Navigate to analytics and select contestant
  const handleSelectContestant = (contestantId: string) => {
    setSelectedContestant(contestantId)
    handleTabChange('analytics')
    addLog(`Navigating to deep performance analytics for contestant: ${contestantId}`)
  }

  // Calculations for drawing high-fidelity SVG Sparklines for running benchmarks
  const renderSparkline = (dataPoints: number[], color: string, id: string) => {
    if (dataPoints.length === 0) return null
    const width = 500
    const height = 120
    const padding = 10

    const maxVal = Math.max(...dataPoints, 1)
    const minVal = Math.min(...dataPoints, 0)
    const valRange = maxVal === minVal ? 1 : maxVal - minVal
    const pointsCount = dataPoints.length === 1 ? 2 : dataPoints.length

    const points = dataPoints.map((val, idx) => {
      const x = (idx / (pointsCount - 1)) * (width - 2 * padding) + padding
      const y = height - ((val - minVal) / valRange) * (height - 2 * padding) - padding
      return { x, y }
    })

    const pathData = points.reduce((acc, p, idx) => 
      idx === 0 ? `M ${p.x} ${p.y}` : `${acc} L ${p.x} ${p.y}`, ''
    )

    const areaPathData = points.length > 0 
      ? `${pathData} L ${points[points.length - 1].x} ${height} L ${points[0].x} ${height} Z`
      : ''

    return (
      <svg className="chart-sparkline" viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none">
        <defs>
          <linearGradient id={`grad-${id}`} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={color} stopOpacity="0.2" />
            <stop offset="100%" stopColor={color} stopOpacity="0.0" />
          </linearGradient>
        </defs>
        
        {/* Draw subtle grid lines */}
        {[0.25, 0.5, 0.75].map((ratio, index) => (
          <line 
            key={index}
            x1="0" 
            y1={height * ratio} 
            x2={width} 
            y2={height * ratio} 
            className="chart-sparkline-grid" 
          />
        ))}

        {/* Shaded Area */}
        <path d={areaPathData} fill={`url(#grad-${id})`} />
        
        {/* Stroke Line */}
        <path d={pathData} className="chart-sparkline-path" stroke={color} />
        
        {/* End glowing indicator node */}
        {points.length > 0 && (
          <circle 
            cx={points[points.length - 1].x} 
            cy={points[points.length - 1].y} 
            r="4" 
            fill={color} 
            filter={`drop-shadow(0 0 6px ${color})`} 
          />
        )}
      </svg>
    )
  }

  // Filtered leaderboard entries based on search input
  const filteredLeaderboard = leaderboard.filter(entry => 
    entry.contestant_id.toLowerCase().includes(searchQuery.toLowerCase())
  )

  // Calculations for analytics tab
  const activeContestantId = selectedContestant || (leaderboard[0]?.contestant_id || null)
  
  const contestantHistory = activeContestantId 
    ? recentSubmissions.filter(s => s.contestant_id === activeContestantId)
    : []

  const bestContestantRun = activeContestantId
    ? leaderboard.find(s => s.contestant_id === activeContestantId)
    : null

  // Global aggregate stats
  const peakThroughput = leaderboard.length > 0 
    ? Math.max(...leaderboard.map(l => l.raw_sustained_tps)) 
    : 0
  const bestLatency = leaderboard.length > 0 
    ? Math.min(...leaderboard.map(l => l.latency_score > 0 ? (10.0 * (1 - (l.latency_score / 100))) : 999)) 
    : 0

  return (
    <div className="app-container">


      {/* Atmospheric Background & Aurora Orbs */}
      <div className="aurora-container">
        <div className="aurora-orb aurora-orb-gold" />
        <div className="aurora-orb aurora-orb-indigo" />
        <div className="aurora-orb aurora-orb-teal" />
      </div>

      {/* Custom Inertia Physics Cursor Follower */}
      {!isTouchDevice && (
        <>
          <div className="custom-cursor-core" style={{ left: `${cursorPos.x}px`, top: `${cursorPos.y}px` }} />
          <div className="custom-cursor-ring" style={{ left: `${ringPos.x}px`, top: `${ringPos.y}px` }} />
        </>
      )}

      {/* Dynamic Cybernetic Cyber Grid Overlay */}
      <div className="cyber-grid-overlay" />

      {/* Futuristic Skeumorphic Header */}
      <header className="app-header-skeu">
        <div className="header-skeu-left">
          <div className="logo-section-skeu">
            <div className="logo-neon-ring">
              <Zap size={20} className="logo-pulse-icon" />
            </div>
            <div className="logo-text-skeu">
              <h1>QuantCraft</h1>
              <p className="quant-subtitle">High-Frequency Trading Sandbox</p>
            </div>
          </div>
        </div>

        {/* Navigation Tabs - Tabbed pages system */}
        <nav className="nav-tabs-skeu">
          <button 
            className={`tab-btn-skeu ${activeTab === 'leaderboard' ? 'active' : ''}`}
            onClick={() => handleTabChange('leaderboard')}
          >
            <Trophy size={16} />
            <span>Leaderboard</span>
          </button>
          <button 
            className={`tab-btn-skeu ${activeTab === 'launchpad' ? 'active' : ''}`}
            onClick={() => handleTabChange('launchpad')}
          >
            <UploadCloud size={16} />
            <span>Sandbox Launchpad</span>
            {activeRun && <span className="tab-status-dot-pulse" />}
          </button>
          <button 
            className={`tab-btn-skeu ${activeTab === 'analytics' ? 'active' : ''}`}
            onClick={() => handleTabChange('analytics')}
          >
            <TrendingUp size={16} />
            <span>Contestant Analytics</span>
          </button>
          <button 
            className={`tab-btn-skeu ${activeTab === 'telemetry' ? 'active' : ''}`}
            onClick={() => handleTabChange('telemetry')}
          >
            <Activity size={16} />
            <span>System Telemetry</span>
          </button>
        </nav>

        {/* LED Infrastructure Lights on the Right */}
        <div className="header-skeu-right">
          <div className="led-cluster">
            <div className="led-panel">
              <span className={`led-light ${wsStatus === 'CONNECTED' ? 'green' : 'amber'}`} />
              <span className="led-label">Live WS Stream</span>
            </div>
            <div className="led-panel">
              <span className="led-light green" />
              <span className="led-label">Host Nodes</span>
            </div>
          </div>
        </div>
      </header>

      {/* Main Pages Content Area */}
      <main className="main-content-skeu">
        <div className={`tab-page-container ${transitioning ? 'page-leave' : 'page-enter'}`}>
        {/* ==================== PAGE 1: LEADERBOARD ==================== */}
        {activeTab === 'leaderboard' && (
          <div className="page-fade-in">
            {/* Top Skeumorphic Live Stats Banner */}
            <div className="skeu-stats-grid">
              <div className="skeu-stat-card">
                <div className="skeu-stat-label">Rank #1 Leader</div>
                <div className="skeu-stat-val text-gold">
                  {leaderboard[0] ? leaderboard[0].contestant_id : "N/A"}
                </div>
                <div className="skeu-stat-footer">
                  Score: {leaderboard[0] ? leaderboard[0].final_score.toFixed(4) : "0.0000"}
                </div>
              </div>
              <div className="skeu-stat-card">
                <div className="skeu-stat-label">Peak Platform Rate</div>
                <div className="skeu-stat-val text-cyan">
                  {peakThroughput > 0 ? `${peakThroughput.toLocaleString()} TPS` : "0 TPS"}
                </div>
                <div className="skeu-stat-footer">Sustained under load</div>
              </div>
              <div className="skeu-stat-card">
                <div className="skeu-stat-label">Optimal Latency</div>
                <div className="skeu-stat-val text-violet">
                  {bestLatency > 0 && bestLatency < 900 ? `${bestLatency.toFixed(2)} ms` : "N/A"}
                </div>
                <div className="skeu-stat-footer">p99 dynamic benchmark</div>
              </div>
              <div className="skeu-stat-card">
                <div className="skeu-stat-label">Verified Sandboxes</div>
                <div className="skeu-stat-val text-emerald">
                  {leaderboard.length}
                </div>
                <div className="skeu-stat-footer">Active compiled builds</div>
              </div>
            </div>

            {/* 3D Gamified Cyber Podium for Top 3 */}
            {leaderboard.length > 0 && (
              <div className="cyber-podium-container page-fade-in">
                {/* 2nd Place Podium */}
                {leaderboard[1] && (
                  <div className="podium-card silver-podium" onClick={() => handleSelectContestant(leaderboard[1].contestant_id)}>
                    <div className="podium-glass-panel glass-panel" onMouseMove={handleCardMouseMove}>
                      <div className="podium-avatar-wrapper">
                        <div className="podium-avatar silver">
                          <span className="avatar-letter">2</span>
                        </div>
                        <div className="avatar-orbital-ring silver" />
                      </div>
                      <div className="podium-details">
                        <h3 className="podium-name">{leaderboard[1].contestant_id}</h3>
                        <div className="podium-score-pill silver">
                          <span className="lbl">COMPOSITE</span>
                          <span className="val">{leaderboard[1].final_score.toFixed(4)}</span>
                        </div>
                        <div className="podium-badge-row">
                          <span className="podium-tag">⚡ {(leaderboard[1].final_score * 0.1).toFixed(2)} ms</span>
                          <span className="podium-tag">📊 {(leaderboard[1].raw_sustained_tps).toLocaleString()} TPS</span>
                        </div>
                      </div>
                      <div className="podium-pedestal silver-pedestal">
                        <div className="pedestal-hologram-grid" />
                        <div className="pedestal-glow-spot" />
                        <span className="pedestal-text">SILVER</span>
                      </div>
                    </div>
                  </div>
                )}

                {/* 1st Place Podium (Center & Tallest) */}
                {leaderboard[0] && (
                  <div className="podium-card gold-podium" onClick={() => handleSelectContestant(leaderboard[0].contestant_id)}>
                    <div className="podium-crown-ambient-glow" />
                    <div className="podium-glass-panel glass-panel" onMouseMove={handleCardMouseMove}>
                      <div className="podium-crown-floating">
                        👑
                        <div className="crown-flare" />
                      </div>
                      <div className="podium-avatar-wrapper">
                        <div className="podium-avatar gold">
                          <span className="avatar-letter">1</span>
                        </div>
                        <div className="avatar-orbital-ring gold" />
                      </div>
                      <div className="podium-details">
                        <h3 className="podium-name glow-gold-text">{leaderboard[0].contestant_id}</h3>
                        <div className="podium-score-pill gold">
                          <span className="lbl">CHAMPION</span>
                          <span className="val">{leaderboard[0].final_score.toFixed(4)}</span>
                        </div>
                        <div className="podium-badge-row">
                          <span className="podium-tag gold-tag">⚡ {(leaderboard[0].final_score * 0.1).toFixed(2)} ms</span>
                          <span className="podium-tag gold-tag">🔥 {(leaderboard[0].raw_sustained_tps).toLocaleString()} TPS</span>
                        </div>
                      </div>
                      <div className="podium-pedestal gold-pedestal">
                        <div className="pedestal-hologram-grid" />
                        <div className="pedestal-glow-spot pulsing" />
                        <span className="pedestal-text">LEADER</span>
                      </div>
                    </div>
                  </div>
                )}

                {/* 3rd Place Podium */}
                {leaderboard[2] && (
                  <div className="podium-card bronze-podium" onClick={() => handleSelectContestant(leaderboard[2].contestant_id)}>
                    <div className="podium-glass-panel glass-panel" onMouseMove={handleCardMouseMove}>
                      <div className="podium-avatar-wrapper">
                        <div className="podium-avatar bronze">
                          <span className="avatar-letter">3</span>
                        </div>
                        <div className="avatar-orbital-ring bronze" />
                      </div>
                      <div className="podium-details">
                        <h3 className="podium-name">{leaderboard[2].contestant_id}</h3>
                        <div className="podium-score-pill bronze">
                          <span className="lbl">COMPOSITE</span>
                          <span className="val">{leaderboard[2].final_score.toFixed(4)}</span>
                        </div>
                        <div className="podium-badge-row">
                          <span className="podium-tag">⚡ {(leaderboard[2].final_score * 0.1).toFixed(2)} ms</span>
                          <span className="podium-tag">📊 {(leaderboard[2].raw_sustained_tps).toLocaleString()} TPS</span>
                        </div>
                      </div>
                      <div className="podium-pedestal bronze-pedestal">
                        <div className="pedestal-hologram-grid" />
                        <div className="pedestal-glow-spot" />
                        <span className="pedestal-text">BRONZE</span>
                      </div>
                    </div>
                  </div>
                )}
              </div>
            )}

            {/* Live Rankings Grid */}
            <div className="glass-panel-skeu glass-panel" style={{ marginTop: '28px' }} onMouseMove={handleCardMouseMove}>
              <div className="panel-title-skeu">
                <h2>
                  <Trophy size={18} className="icon-gold animation-pulse" />
                  Live Leaderboard Standings
                </h2>
                <div className="search-skeu-wrapper">
                  <Search size={14} className="search-icon-skeu" />
                  <input 
                    type="text" 
                    placeholder="Search contestant..." 
                    value={searchQuery}
                    onChange={(e) => setSearchQuery(e.target.value)}
                    className="search-input-skeu"
                  />
                </div>
              </div>

              <div className="table-skeu-container">
                <table className="table-skeu">
                  <thead>
                    <tr>
                      <th>Rank</th>
                      <th>Contestant ID</th>
                      <th>Sandbox Status</th>
                      <th>Correctness (30%)</th>
                      <th>Average Latency</th>
                      <th>Throughput Rating</th>
                      <th>Composite Score</th>
                    </tr>
                  </thead>
                  <tbody>
                    {filteredLeaderboard.length === 0 ? (
                      <tr>
                        <td colSpan={7} style={{ textAlign: 'center', padding: '60px 0', color: 'var(--text-muted)' }}>
                          No verified contestant benchmarks published yet.
                        </td>
                      </tr>
                    ) : (
                      filteredLeaderboard.map((entry, index) => {
                        const rankClass = index === 0 ? 'gold' : index === 1 ? 'silver' : index === 2 ? 'bronze' : '';
                        const isHighTps = entry.raw_sustained_tps > 15000;
                        const isLowLatency = entry.latency_score > 85;
                        
                        return (
                          <tr key={`${entry.contestant_id}-${index}`} onClick={() => handleSelectContestant(entry.contestant_id)} className="row-skeu-interactive">
                            <td>
                              <div className="rank-badge-skeu">
                                <span className={`rank-num-skeu ${rankClass}`}>
                                  {index + 1}
                                </span>
                              </div>
                            </td>
                            <td className="contestant-skeu-id">
                              <div className="contestant-name-wrapper">
                                {entry.contestant_id}
                                {index === 0 && <span className="trophy-tag gold-glow">👑</span>}
                                {index === 1 && <span className="trophy-tag silver-glow">⭐</span>}
                                {index === 2 && <span className="trophy-tag bronze-glow">✨</span>}
                              </div>
                            </td>
                            <td>
                              <span className="badge-skeu success">
                                {entry.status}
                              </span>
                            </td>
                            <td style={{ color: entry.correctness_score >= 99 ? 'var(--emerald)' : 'var(--orange)' }}>
                              {entry.correctness_score.toFixed(3)}%
                            </td>
                            <td className="font-mono">
                              <span className="latency-badge-glow">
                                {entry.latency_score > 0 ? `${(10.0 * (1 - (entry.latency_score / 100))).toFixed(2)} ms` : `>10.00 ms`}
                                {isLowLatency && <span className="lightning-flare">⚡</span>}
                              </span>
                            </td>
                            <td className="font-mono">
                              <span className="tps-badge-glow">
                                {entry.raw_sustained_tps > 0 ? `${(entry.raw_sustained_tps).toLocaleString()} TPS` : '0 TPS'}
                                {isHighTps && <span className="fire-flare">🔥</span>}
                              </span>
                            </td>
                            <td className="final-score-skeu">{entry.final_score.toFixed(4)}</td>
                          </tr>
                        );
                      })
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          </div>
        )}

        {/* ==================== PAGE 2: LAUNCHPAD ==================== */}
        {activeTab === 'launchpad' && (
          <div className="page-fade-in launchpad-layout">
            <div className="launchpad-grid-columns">
              
              {/* Left Column: Skeumorphic Uploader Panel */}
              <div className="glass-panel-skeu-control glass-panel" onMouseMove={handleCardMouseMove}>
                <div className="panel-title-skeu">
                  <h2>
                    <UploadCloud size={18} className="icon-cyan" />
                    Sandbox Deployment Console
                  </h2>
                </div>

                <div className="uploader-skeu-body">
                  <div className="control-dial-row">
                    <div className="skeu-input-group">
                      <label className="skeu-input-label">Contestant Key</label>
                      <input 
                        type="text" 
                        placeholder="e.g. quant_master_alpha" 
                        value={contestantIdInput}
                        onChange={(e) => setContestantIdInput(e.target.value)}
                        className="input-skeu-text"
                      />
                    </div>
                  </div>

                  <div className="skeu-input-group">
                    <label className="skeu-input-label">Linux Static ELF Binary</label>
                    <div 
                      className={`dropzone-skeu ${isDragOver ? 'dragover' : ''} ${selectedFile ? 'has-file' : ''}`}
                      onDragOver={handleDragOver}
                      onDragLeave={handleDragLeave}
                      onDrop={handleDrop}
                      onClick={() => fileInputRef.current?.click()}
                    >
                      <input 
                        type="file" 
                        ref={fileInputRef}
                        onChange={handleFileSelect}
                        style={{ display: 'none' }}
                      />
                      <FileCode size={36} className="dropzone-skeu-icon" />
                      <p className="dropzone-skeu-text">Drag & drop static ELF binary</p>
                      <p className="dropzone-skeu-subtext">Compiles natively into ubuntu container sandbox</p>
                    </div>
                  </div>

                  {selectedFile && (
                    <div className="selected-file-skeu">
                      <div className="selected-file-skeu-info">
                        <CheckCircle size={14} className="text-emerald" />
                        <span>{selectedFile.name} ({(selectedFile.size / 1024 / 1024).toFixed(2)} MB)</span>
                      </div>
                      <button className="remove-file-skeu-btn" onClick={() => setSelectedFile(null)}>
                        <XCircle size={16} />
                      </button>
                    </div>
                  )}

                  {uploadError && (
                    <div className="status-banner-skeu error">
                      <AlertTriangle size={14} />
                      <span>{uploadError}</span>
                    </div>
                  )}

                  {uploadSuccess && (
                    <div className="status-banner-skeu success">
                      <CheckCircle size={14} />
                      <span>{uploadSuccess}</span>
                    </div>
                  )}

                  <button 
                    className="btn-skeu-primary" 
                    onClick={handleUploadSubmit}
                    disabled={isUploading || !selectedFile || !contestantIdInput.trim()}
                    style={{ width: '100%', marginTop: '24px' }}
                  >
                    {isUploading ? (
                      <>
                        <RefreshCw size={16} className="icon-spin" />
                        <span>{uploadProgress}</span>
                      </>
                    ) : (
                      <>
                        <Zap size={16} />
                        <span>Deploy Benchmark Sandbox</span>
                      </>
                    )}
                  </button>
                </div>
              </div>

              {/* Right Column: Execution Monitor Panel */}
              <div className="glass-panel-skeu-monitor glass-panel" onMouseMove={handleCardMouseMove}>
                <div className="panel-title-skeu">
                  <h2>
                    <Activity size={18} className="icon-pulse" />
                    Active Sandbox Telemetry
                  </h2>
                </div>

                <div className="monitor-skeu-body">
                  {activeRun ? (
                    <div className="active-monitor-running">
                      <div className="active-monitor-info">
                        <div className="monitor-run-details">
                          <h3>Contestant: {activeRun.contestant_id}</h3>
                          <p className="font-mono">Task ID: {activeRun.run_id}</p>
                        </div>
                        <span className="badge-skeu info-pulse">
                          {activeRun.status}
                        </span>
                      </div>

                      {/* Realistic Multi-State Progress Bar */}
                      <div className="skeu-progress-bar-container">
                        <div className="skeu-progress-phases">
                          <span className={activeRun.status === 'deploying' || activeRun.status === 'running' || activeRun.status === 'validating' ? 'completed' : ''}>Deploy</span>
                          <span className={activeRun.status === 'running' || activeRun.status === 'validating' ? 'completed' : ''}>Run</span>
                          <span className={activeRun.status === 'validating' ? 'completed' : ''}>Validate</span>
                        </div>
                        <div className="skeu-progress-track">
                          <div 
                            className="skeu-progress-fill" 
                            style={{ 
                              width: activeRun.status === 'deploying' ? '33%' : activeRun.status === 'running' ? '66%' : '100%',
                              backgroundColor: activeRun.status === 'validating' ? 'var(--orange)' : 'var(--cyan)'
                            }} 
                          />
                        </div>
                      </div>

                      {/* Micro-Metrics Digital Gauges */}
                      {activeRun.metrics.length > 0 ? (
                        <>
                          <div className="digital-gauges-row">
                            <div className="digital-gauge-card">
                              <span className="digital-gauge-label">Throughput</span>
                              <span className="digital-gauge-value text-cyan">
                                {activeRun.metrics[activeRun.metrics.length - 1].throughput_tps.toLocaleString()}
                              </span>
                              <span className="digital-gauge-unit">TPS</span>
                            </div>
                            <div className="digital-gauge-card">
                              <span className="digital-gauge-label">Latency</span>
                              <span className="digital-gauge-value text-violet">
                                {activeRun.metrics[activeRun.metrics.length - 1].p99_latency_us.toFixed(1)}
                              </span>
                              <span className="digital-gauge-unit">us (p99)</span>
                            </div>
                            <div className="digital-gauge-card">
                              <span className="digital-gauge-label">Error Rate</span>
                              <span className={`digital-gauge-value ${activeRun.metrics[activeRun.metrics.length - 1].error_rate > 0 ? 'text-rose' : 'text-emerald'}`}>
                                {(activeRun.metrics[activeRun.metrics.length - 1].error_rate * 100).toFixed(2)}%
                              </span>
                              <span className="digital-gauge-unit">fills</span>
                            </div>
                          </div>

                          {/* SVG Charts */}
                          <div className="skeu-chart-card">
                            <div className="skeu-chart-header">
                              <span>Throughput Trend (TPS)</span>
                              <span className="text-cyan font-mono text-sm">LIVE</span>
                            </div>
                            {renderSparkline(activeRun.metrics.map(m => m.throughput_tps), 'var(--cyan)', 'tps')}
                          </div>

                          <div className="skeu-chart-card">
                            <div className="skeu-chart-header">
                              <span>p99 Response Time (us)</span>
                              <span className="text-violet font-mono text-sm">LIVE</span>
                            </div>
                            {renderSparkline(activeRun.metrics.map(m => m.p99_latency_us), 'var(--violet)', 'latency')}
                          </div>
                        </>
                      ) : (
                        <div className="monitor-awaiting-telemetry">
                          <RefreshCw size={24} className="icon-spin text-cyan" />
                          <p>Sandbox deployed. Waiting for WebSocket load generators to bind orderbooks...</p>
                        </div>
                      )}
                    </div>
                  ) : (
                    <div className="monitor-skeu-idle">
                      <Zap size={32} className="text-muted" style={{ opacity: 0.3, marginBottom: '12px' }} />
                      <h3>Sandbox Engine Idle</h3>
                      <p>Upload a Linux binary in the launchpad to watch real-time HFT validation telemetry.</p>
                    </div>
                  )}
                </div>
              </div>

            </div>
          </div>
        )}

        {/* ==================== PAGE 3: CONTESTANT ANALYTICS ==================== */}
        {activeTab === 'analytics' && (
          <div className="page-fade-in analytics-layout">
            {/* Contestant Selector Dashboard */}
            <div className="glass-panel-skeu glass-panel" style={{ marginBottom: '24px' }} onMouseMove={handleCardMouseMove}>
              <div className="panel-title-skeu" style={{ borderBottom: 'none' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '12px' }}>
                  <TrendingUp size={18} className="icon-violet" />
                  <h2>Contestant Deep-Dive Analysis</h2>
                </div>
                <div className="dropdown-skeu-container">
                  <label className="dropdown-skeu-label">Select Contestant:</label>
                  <select 
                    value={activeContestantId || ''} 
                    onChange={(e) => setSelectedContestant(e.target.value)}
                    className="select-skeu"
                  >
                    {leaderboard.map((sub, index) => (
                      <option key={`${sub.contestant_id}-${index}`} value={sub.contestant_id}>
                        {sub.contestant_id}
                      </option>
                    ))}
                    {leaderboard.length === 0 && <option value="">No contestants benchmarked</option>}
                  </select>
                </div>
              </div>
            </div>

            {activeContestantId ? (
              <div className="analytics-details-grid">
                
                {/* Score Decomposition */}
                <div className="glass-panel-skeu glass-panel" onMouseMove={handleCardMouseMove}>
                  <div className="panel-title-skeu">
                    <h2>Decomposition Breakdown</h2>
                  </div>

                  <div className="analytics-metrics-bars">
                    {bestContestantRun && (
                      <div className="score-bars-wrapper">
                        
                        <div className="decomposition-bar-group">
                          <div className="decomposition-bar-header">
                            <span className="decomposition-title">
                              <CheckCircle size={14} className="text-emerald" />
                              Correctness Matching (30%)
                            </span>
                            <span className="decomposition-value font-mono">
                              {bestContestantRun.correctness_score.toFixed(3)}%
                            </span>
                          </div>
                          <div className="decomposition-bar-track">
                            <div className="decomposition-bar-fill emerald" style={{ width: `${bestContestantRun.correctness_score}%` }} />
                          </div>
                        </div>

                        <div className="decomposition-bar-group">
                          <div className="decomposition-bar-header">
                            <span className="decomposition-title">
                              <Clock size={14} className="text-cyan" />
                              Latency Rating (40%)
                            </span>
                            <span className="decomposition-value font-mono">
                              {bestContestantRun.latency_score.toFixed(1)}/100
                            </span>
                          </div>
                          <div className="decomposition-bar-track">
                            <div className="decomposition-bar-fill cyan" style={{ width: `${bestContestantRun.latency_score}%` }} />
                          </div>
                          <span className="decomposition-sub-label">Avg P99 response: {bestContestantRun.latency_score > 0 ? (10.0 * (1 - (bestContestantRun.latency_score / 100))).toFixed(2) : ">10.00"} ms</span>
                        </div>

                        <div className="decomposition-bar-group">
                          <div className="decomposition-bar-header">
                            <span className="decomposition-title">
                              <Activity size={14} className="text-violet" />
                              Throughput Rating (30%)
                            </span>
                            <span className="decomposition-value font-mono">
                              {bestContestantRun.throughput_score.toFixed(1)}/100
                            </span>
                          </div>
                          <div className="decomposition-bar-track">
                            <div className="decomposition-bar-fill violet" style={{ width: `${bestContestantRun.throughput_score}%` }} />
                          </div>
                          <span className="decomposition-sub-label">Sustained rate: {(bestContestantRun.raw_sustained_tps).toLocaleString()} TPS</span>
                        </div>

                      </div>
                    )}
                  </div>
                </div>

                {/* Telemetry Run History */}
                <div className="glass-panel-skeu glass-panel" onMouseMove={handleCardMouseMove}>
                  <div className="panel-title-skeu">
                    <h2>Historical Benchmark Submissions</h2>
                  </div>

                  <div className="analytics-history-list">
                    {contestantHistory.length === 0 ? (
                      <p style={{ textAlign: 'center', color: 'var(--text-muted)', padding: '40px 0' }}>
                        No submission history for this contestant.
                      </p>
                    ) : (
                      contestantHistory.map((sub, index) => (
                        <div key={`history-${sub.id || 'run'}-${index}`} className="skeu-history-card">
                          <div className="skeu-history-card-header">
                            <span className={`badge-skeu ${sub.status === 'finished' ? 'success' : 'error'}`}>
                              {sub.status}
                            </span>
                            <span className="skeu-history-card-date">
                              {new Date(sub.created_at).toLocaleDateString()} at {new Date(sub.created_at).toLocaleTimeString()}
                            </span>
                          </div>

                          {sub.status === 'failed' ? (
                            <div className="skeu-history-error-banner">
                              <AlertTriangle size={14} />
                              <span>Error: {sub.error_msg || "Binary crash during load test"}</span>
                            </div>
                          ) : (
                            <div className="skeu-history-metrics">
                              <div className="skeu-history-metric-col">
                                <span className="val">{sub.final_score.toFixed(4)}</span>
                                <span className="lbl">Composite</span>
                              </div>
                              <div className="skeu-history-metric-col">
                                <span className="val">{sub.latency_score > 0 ? (10.0 * (1 - (sub.latency_score / 100))).toFixed(2) : ">10.00"} ms</span>
                                <span className="lbl">p99 Latency</span>
                              </div>
                              <div className="skeu-history-metric-col">
                                <span className="val">{(sub.raw_sustained_tps).toLocaleString()}</span>
                                <span className="lbl">Throughput (TPS)</span>
                              </div>
                            </div>
                          )}
                        </div>
                      ))
                    )}
                  </div>
                </div>

              </div>
            ) : (
              <div className="glass-panel-skeu" style={{ padding: '60px', textAlign: 'center', color: 'var(--text-muted)' }}>
                <Info size={24} style={{ marginBottom: '12px' }} />
                <h3>No Contestants Loaded</h3>
                <p>Deploy a sandbox engine first to start analyzing contestant telemetry.</p>
              </div>
            )}
          </div>
        )}

        {/* ==================== PAGE 4: TELEMETRY CONSOLE ==================== */}
        {activeTab === 'telemetry' && (
          <div className="page-fade-in telemetry-layout">
            <div className="telemetry-grid-columns">
              
              {/* Interactive Linux Terminal Log Viewer */}
              <div className="glass-panel-skeu terminal-panel glass-panel" onMouseMove={handleCardMouseMove}>
                <div className="panel-title-skeu">
                  <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                    <TerminalIcon size={16} className="text-cyan" />
                    <h2>HFT Telemetry Console Stream</h2>
                  </div>
                  <span className="font-mono text-muted text-xs">PAGER=cat</span>
                </div>

                <div className="terminal-body-skeu">
                  <div className="terminal-banner">
                    <p>QuantCraft Platform Telemetry System -- Version 2.0.26</p>
                    <p>Secure pipeline stream console online. Listening for Postgres and Redis streams...</p>
                  </div>
                  <div className="terminal-logs-stream">
                    {consoleLogs.map((log, index) => (
                      <p key={`log-${index}-${log.slice(0, 20)}`} className="terminal-log-row">
                        {log}
                      </p>
                    ))}
                    <div ref={consoleBottomRef} />
                  </div>
                </div>
              </div>

              {/* Host Infrastructure Containers */}
              <div className="glass-panel-skeu infra-panel glass-panel" onMouseMove={handleCardMouseMove}>
                <div className="panel-title-skeu">
                  <h2>
                    <Server size={18} className="text-violet" />
                    Node Host Containers
                  </h2>
                </div>

                <div className="infra-body-skeu">
                  <div className="container-status-row">
                    <div className="container-badge-skeu">
                      <div className="container-details">
                        <h4>iicpc-postgres</h4>
                        <p>TimescaleDB hypertable</p>
                      </div>
                      <div className="container-led-indicator">
                        <span className="led-light green inline" />
                        <span className="status-label">Port 5432</span>
                      </div>
                    </div>

                    <div className="container-badge-skeu">
                      <div className="container-details">
                        <h4>iicpc-redis</h4>
                        <p>Real-time updates & sorted sets</p>
                      </div>
                      <div className="container-led-indicator">
                        <span className="led-light green inline" />
                        <span className="status-label">Port 6379</span>
                      </div>
                    </div>

                    <div className="container-badge-skeu">
                      <div className="container-details">
                        <h4>iicpc-minio</h4>
                        <p>S3 binary storage</p>
                      </div>
                      <div className="container-led-indicator">
                        <span className="led-light green inline" />
                        <span className="status-label">Port 9000</span>
                      </div>
                    </div>

                    <div className="container-badge-skeu">
                      <div className="container-details">
                        <h4>iicpc-api</h4>
                        <p>Submission REST gateway</p>
                      </div>
                      <div className="container-led-indicator">
                        <span className="led-light green inline" />
                        <span className="status-label">Port 8081</span>
                      </div>
                    </div>

                    <div className="container-badge-skeu">
                      <div className="container-details">
                        <h4>iicpc-aggregator</h4>
                        <p>Consumer Group telemetry</p>
                      </div>
                      <div className="container-led-indicator">
                        <span className="led-light green inline" />
                        <span className="status-label">Stream active</span>
                      </div>
                    </div>
                  </div>
                </div>
              </div>

            </div>
          </div>
        )}

      </div>
      </main>
    </div>
  )
}

export default App
